package llm

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bornholm/genai/llm"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/i18n"
)

// forceAnswerInstruction est injecté dans l'historique lorsque le plafond
// d'appels d'outils est atteint. Plutôt que d'interdire les outils au niveau du
// protocole (ToolChoiceNone) — ce que certains modèles (ex. MiniMax) traduisent
// en balisage d'appel d'outil au format texte qui fuite dans la réponse — on
// demande explicitement à l'agent de conclure avec les informations dont il
// dispose, en signalant ce qui manque.
//
// La formulation est délibérément restrictive : « réponds avec ce que tu as »
// est, sur une demande de citation (« montre le code exact »), une incitation
// directe à combler le manque en fabriquant un extrait plausible — d'autant
// plus que le plafond est atteint précisément quand les outils n'ont pas
// trouvé. L'aveu d'échec doit donc être présenté comme la conclusion attendue,
// pas comme un repli à mentionner en passant.
//
// Elle est servie dans la langue de l'utilisateur : ce message ferme le
// contexte, juste avant la réponse finale — le laisser en français y
// contredirait la directive de langue au moment où elle pèse le plus.
func forceAnswerInstruction(ctx context.Context) string {
	return i18n.T(ctx, "prompt.force_answer")
}

// ChatAgent implémente port.ChatAgent au-dessus d'un llm.Client genai.
//
// Les serveurs MCP ne sont pas résolus une fois pour toutes : ils sont lus sur
// le model.Agent reçu à chaque appel — l'appelant peut donc en ajouter à
// l'agent configuré (cf. service.ChatService, serveurs MCP de persona) — et
// chaque session de chat obtient sa propre connexion MCP (cf.
// toolsForSession), créée à la demande lors de son premier message
// nécessitant des outils — nécessaire pour que le templating des en-têtes
// (cf. mcp.go, port.MCPIdentity) puisse réellement scoper les ressources
// d'un serveur MCP par session : certains serveurs MCP (ex. LeaSH) résolvent
// ce scope une seule fois, à l'établissement de la connexion, jamais à
// chaque appel d'outil.
type ChatAgent struct {
	client llm.Client
	// media, s'il est non nil, recueille les images et autres médias que les
	// outils MCP renvoient, pour que l'agent puisse les montrer plutôt que
	// seulement les mentionner (cf. storeToolMedia). Nil désactive la
	// fonctionnalité : les médias sont alors laissés de côté, comme avant.
	media port.ToolMediaStore

	mu             sync.Mutex
	toolsBySession map[string]*sessionTools
}

// ChatAgentOption configure un aspect optionnel de l'agent.
type ChatAgentOption func(*ChatAgent)

// WithToolMediaStore branche le stockage des médias renvoyés par les outils
// MCP. Sans lui, un outil répondant par une image ne peut que la décrire.
func WithToolMediaStore(store port.ToolMediaStore) ChatAgentOption {
	return func(a *ChatAgent) {
		a.media = store
	}
}

// NewChatAgent construit un port.ChatAgent à partir d'un llm.Client déjà
// configuré pour le provider de l'agent (voir NewClient).
func NewChatAgent(client llm.Client, funcs ...ChatAgentOption) *ChatAgent {
	a := &ChatAgent{client: client}
	for _, fn := range funcs {
		fn(a)
	}
	return a
}

var _ port.ChatAgent = (*ChatAgent)(nil)

// StreamReply envoie l'historique à l'agent et retransmet les fragments.
// Le consommateur DOIT lire jusqu'à fermeture du channel ou annulation de
// ctx pour éviter toute fuite de goroutine (cf. PLAN.md §Phase 4).
//
// Sans serveur MCP configuré, la réponse est streamée token par token
// (comportement historique). Avec des outils disponibles, la résolution des
// appels d'outils passe par de simples appels de complétion (non streamés —
// reconstruire des appels d'outils à partir de deltas streamés est
// spécifique à chaque provider) ; seule la réponse finale, une fois tous les
// outils résolus, est livrée au consommateur (cf. streamWithTools).
func (a *ChatAgent) StreamReply(ctx context.Context, agent model.Agent, history []model.Message) (<-chan port.ChatChunk, error) {
	messages := toLLMMessages(ctx, agent.SystemPrompt, len(agent.MCPServers) > 0, history)

	if len(agent.MCPServers) == 0 {
		return a.streamPlain(ctx, messages, agent.MaxCompletionTokens, agent.ReasoningEffort)
	}

	tools, err := a.toolsForSession(ctx, agent.MCPServers)
	if err != nil {
		return nil, fmt.Errorf("connexion aux serveurs MCP: %w", err)
	}
	return a.streamWithTools(ctx, messages, tools, agent.MaxCompletionTokens, agent.MaxSequentialToolCalls, agent.ToolTimeout, agent.ReasoningEffort)
}

// reasoningOpt retourne l'option de complétion activant le raisonnement au
// niveau d'effort donné, ou une option neutre si aucun n'est configuré. Un
// modèle qui ne supporte pas le raisonnement ignore simplement l'option ; à
// l'inverse, un raisonnement spontané reste extrait même sans cette option.
func reasoningOpt(effort string) llm.ChatCompletionOptionFunc {
	if effort == "" {
		return func(*llm.ChatCompletionOptions) {}
	}
	return llm.WithReasoning(llm.NewReasoningOptions(llm.ReasoningEffort(effort)))
}

// deltaReasoning extrait le fragment de raisonnement d'un delta de streaming,
// si le provider en expose (cf. llm.ReasoningStreamDelta).
func deltaReasoning(delta llm.StreamDelta) string {
	if rd, ok := delta.(llm.ReasoningStreamDelta); ok {
		return rd.Reasoning()
	}
	return ""
}

// respReasoning extrait le raisonnement d'une réponse de complétion (non
// streamée), si le provider en expose (cf. llm.ReasoningChatCompletionResponse).
func respReasoning(resp llm.ChatCompletionResponse) string {
	if rr, ok := resp.(llm.ReasoningChatCompletionResponse); ok {
		return rr.Reasoning()
	}
	return ""
}

// toolsForSession retourne les outils des servers pour la session portée par
// ctx (cf. port.MCPIdentityFromContext), en réutilisant la connexion déjà
// établie pour cette session le cas échéant — une seule connexion MCP par
// session de chat, réutilisée pour tous ses messages (cf. doc ChatAgent).
//
// Le cache est indexé sur la seule session : servers ne dépend que de l'agent
// du projet et des personas de son propriétaire, tous deux invariants pour une
// session donnée à configuration fixée.
func (a *ChatAgent) toolsForSession(ctx context.Context, servers []model.MCPServer) ([]llm.Tool, error) {
	identity, _ := port.MCPIdentityFromContext(ctx)
	key := identity.SessionID

	a.mu.Lock()
	if st, ok := a.toolsBySession[key]; ok {
		a.mu.Unlock()
		slog.DebugContext(ctx, "réutilisation de la connexion MCP de la session", "session", key, "tools", len(st.tools))
		return st.tools, nil
	}
	a.mu.Unlock()

	// L'établissement de la connexion (I/O réseau + backoff de reconnexion) se
	// fait hors du verrou : une session dont le serveur MCP est lent ou en
	// échec ne doit pas bloquer les autres sessions le temps de ses tentatives.
	st, err := newSessionTools(ctx, servers)
	if err != nil {
		return nil, err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	// Course bénigne : une autre requête de la même session a pu établir la
	// connexion pendant notre tentative — on conserve la sienne (déjà en
	// cache) et on libère la nôtre pour ne pas laisser une connexion orpheline.
	if existing, ok := a.toolsBySession[key]; ok {
		st.stop()
		return existing.tools, nil
	}
	slog.InfoContext(ctx, "connexion MCP établie pour la session", "session", key, "tools", len(st.tools))
	if a.toolsBySession == nil {
		a.toolsBySession = make(map[string]*sessionTools)
	}
	a.toolsBySession[key] = st
	return st.tools, nil
}

// ForgetSession implémente port.ChatAgent.
func (a *ChatAgent) ForgetSession(sessionID string) {
	a.mu.Lock()
	st, ok := a.toolsBySession[sessionID]
	delete(a.toolsBySession, sessionID)
	a.mu.Unlock()

	if ok {
		st.stop()
	}
}

func (a *ChatAgent) streamPlain(ctx context.Context, messages []llm.Message, maxCompletionTokens int, reasoningEffort string) (<-chan port.ChatChunk, error) {
	stream, err := a.client.ChatCompletionStream(ctx, llm.WithMessages(messages...), llm.WithMaxCompletionTokens(maxCompletionTokens), reasoningOpt(reasoningEffort))
	if err != nil {
		return nil, fmt.Errorf("démarrage du streaming LLM: %w", err)
	}

	out := make(chan port.ChatChunk)
	go func() {
		defer close(out)
		// Annonce l'étape de rédaction dès l'ouverture du flux : en streaming
		// pur, les tokens arrivent presque aussitôt.
		if !sendOrCancel(ctx, out, port.ChatChunk{Stage: port.StageGenerating}) {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case chunk, ok := <-stream:
				if !ok {
					return
				}
				if err := chunk.Error(); err != nil {
					select {
					case out <- port.ChatChunk{Err: err}:
					case <-ctx.Done():
					}
					return
				}
				result := port.ChatChunk{Done: chunk.IsComplete()}
				if delta := chunk.Delta(); delta != nil {
					result.Content = delta.Content()
					result.Reasoning = deltaReasoning(delta)
				}
				select {
				case out <- result:
				case <-ctx.Done():
					return
				}
				if result.Done {
					return
				}
			}
		}
	}()

	return out, nil
}

// streamWithTools résout les appels d'outils par itérations successives de
// complétion non streamée (cf. StreamReply), puis livre la réponse finale en
// un seul fragment de contenu suivi du fragment Done.
//
// maxIterations borne le nombre d'allers-retours outil↔LLM enchaînés. Une
// fois ce plafond atteint sans que le modèle n'ait produit de réponse
// textuelle, une dernière complétion est demandée en interdisant tout nouvel
// appel d'outil (ToolChoiceNone) : l'agent doit répondre à l'utilisateur à
// partir du contexte déjà collecté, plutôt que de renvoyer une erreur ou de
// continuer à appeler des outils indéfiniment.
func (a *ChatAgent) streamWithTools(ctx context.Context, messages []llm.Message, tools []llm.Tool, maxCompletionTokens, maxIterations int, toolTimeout time.Duration, reasoningEffort string) (<-chan port.ChatChunk, error) {
	out := make(chan port.ChatChunk)
	go func() {
		defer close(out)

		for i := 0; i < maxIterations; i++ {
			// Avant chaque complétion pouvant appeler des outils, l'agent
			// « réfléchit » (résolution non streamée, potentiellement lente).
			if !sendOrCancel(ctx, out, port.ChatChunk{Stage: port.StageThinking}) {
				return
			}
			resp, err := a.client.ChatCompletion(ctx,
				llm.WithMessages(messages...),
				llm.WithTools(tools...),
				llm.WithToolChoice(llm.ToolChoiceAuto),
				llm.WithMaxCompletionTokens(maxCompletionTokens),
				reasoningOpt(reasoningEffort),
			)
			if err != nil {
				sendOrCancel(ctx, out, port.ChatChunk{Err: fmt.Errorf("complétion LLM avec outils: %w", err)})
				return
			}

			// Le raisonnement précédant la décision (appel d'outil ou réponse)
			// est émis dès qu'il est disponible.
			if reasoning := respReasoning(resp); reasoning != "" {
				if !sendOrCancel(ctx, out, port.ChatChunk{Reasoning: reasoning}) {
					return
				}
			}

			toolCalls := resp.ToolCalls()
			slog.DebugContext(ctx, "réponse LLM avec outils", "iteration", i, "tools_proposed", len(tools), "tool_calls", len(toolCalls))
			if len(toolCalls) == 0 {
				if !sendOrCancel(ctx, out, port.ChatChunk{Stage: port.StageGenerating}) {
					return
				}
				if !sendOrCancel(ctx, out, port.ChatChunk{Content: resp.Message().Content()}) {
					return
				}
				sendOrCancel(ctx, out, port.ChatChunk{Done: true})
				return
			}

			messages = append(messages, llm.NewToolCallsMessage(toolCalls...))
			turn := []model.Message{toolCallsRecord(toolCalls)}
			for _, tc := range toolCalls {
				toolMsg, ok := a.runToolCall(ctx, out, tc, tools, toolTimeout)
				if !ok {
					// ctx annulé pendant l'envoi d'un fragment : on arrête.
					return
				}
				messages = append(messages, toolMsg)
				turn = append(turn, toolResultRecord(tc, toolMsg))
			}
			// Le tour est complet (chaque appel a son résultat) : on le remonte
			// pour persistance, afin qu'il soit rejoué dans le contexte des
			// tours suivants (cf. port.ChatChunk.ToolTurn).
			if !sendOrCancel(ctx, out, port.ChatChunk{ToolTurn: turn}) {
				return
			}
		}

		// Plafond d'appels d'outils atteint : plutôt que d'interdire les outils
		// au niveau du protocole (ToolChoiceNone, source de fuites de balisage
		// chez certains modèles), on réécrit l'historique en y injectant une
		// consigne de conclusion, puis on laisse l'agent formuler sa réponse
		// (dégradée si besoin) à partir de ce qu'il a collecté.
		slog.WarnContext(ctx, "plafond d'appels d'outils atteint, consigne de conclusion injectée", "max_iterations", maxIterations)
		if !sendOrCancel(ctx, out, port.ChatChunk{Stage: port.StageGenerating}) {
			return
		}
		messages = append(messages, llm.NewMessage(llm.RoleUser, forceAnswerInstruction(ctx)))
		resp, err := a.client.ChatCompletion(ctx,
			llm.WithMessages(messages...),
			llm.WithTools(tools...),
			llm.WithMaxCompletionTokens(maxCompletionTokens),
			reasoningOpt(reasoningEffort),
		)
		if err != nil {
			sendOrCancel(ctx, out, port.ChatChunk{Err: fmt.Errorf("réponse finale après plafond d'appels d'outils: %w", err)})
			return
		}
		if reasoning := respReasoning(resp); reasoning != "" {
			if !sendOrCancel(ctx, out, port.ChatChunk{Reasoning: reasoning}) {
				return
			}
		}
		if !sendOrCancel(ctx, out, port.ChatChunk{Content: resp.Message().Content()}) {
			return
		}
		sendOrCancel(ctx, out, port.ChatChunk{Done: true})
	}()

	return out, nil
}

// runToolCall exécute un appel d'outil en encadrant sa durée (toolTimeout) et
// en émettant les fragments de cycle de vie (Start/End, succès comme échec).
//
// Un échec d'outil n'est PAS fatal : plutôt que d'interrompre toute la réponse,
// on renvoie au modèle un message d'outil décrivant l'erreur — l'agent peut
// alors réagir (réessayer autrement, ou formuler une réponse dégradée). Cela
// préserve aussi l'invariant du protocole LLM : à chaque appel d'outil doit
// répondre un message d'outil, sans quoi la complétion suivante échouerait.
//
// Retourne ok=false uniquement si ctx a été annulé pendant l'émission d'un
// fragment — signal pour l'appelant d'arrêter immédiatement.
func (a *ChatAgent) runToolCall(ctx context.Context, out chan<- port.ChatChunk, tc llm.ToolCall, tools []llm.Tool, toolTimeout time.Duration) (llm.ToolMessage, bool) {
	slog.InfoContext(ctx, "appel d'outil MCP", "name", tc.Name())
	// Retour visuel dans le chat : signale l'appel d'outil avant de l'exécuter,
	// pour que l'utilisateur voie l'agent « travailler » pendant la résolution
	// (souvent plus lente qu'un token).
	if !sendOrCancel(ctx, out, port.ChatChunk{Tool: &port.ToolActivity{Name: tc.Name(), Phase: port.ToolPhaseStart}}) {
		return nil, false
	}

	// Timeout par outil : un serveur MCP qui pend ne doit pas bloquer toute la
	// génération. ctx reste parent, donc une annulation globale est respectée.
	toolCtx := ctx
	if toolTimeout > 0 {
		var cancel context.CancelFunc
		toolCtx, cancel = context.WithTimeout(ctx, toolTimeout)
		defer cancel()
	}

	start := time.Now()
	toolMsg, err := llm.ExecuteToolCall(toolCtx, tc, tools...)
	durationMS := time.Since(start).Milliseconds()

	if err != nil {
		slog.WarnContext(ctx, "échec de l'exécution d'un outil MCP, poursuite dégradée", "name", tc.Name(), "error", err, "duration_ms", durationMS)
		// On réinjecte l'erreur comme résultat d'outil : le modèle en est
		// informé et poursuit, et l'invariant « une réponse par appel » tient.
		toolMsg = llm.NewToolMessage(tc.ID(), llm.NewToolResult(fmt.Sprintf("Erreur lors de l'exécution de l'outil : %v", err)))
		sendOrCancel(ctx, out, port.ChatChunk{Tool: &port.ToolActivity{Name: tc.Name(), Phase: port.ToolPhaseEnd, Err: err, DurationMS: durationMS}})
		return toolMsg, true
	}

	toolMsg = a.storeToolMedia(ctx, tc, toolMsg)

	sendOrCancel(ctx, out, port.ChatChunk{Tool: &port.ToolActivity{Name: tc.Name(), Phase: port.ToolPhaseEnd, DurationMS: durationMS}})
	return toolMsg, true
}

// storeToolMedia remplace les médias joints au résultat d'un outil par les URL
// auxquelles ils sont désormais servis, ajoutées au texte du résultat.
//
// C'est ce qui rend une image *montrable* : le modèle reçoit une adresse qu'il
// peut insérer dans sa réponse en Markdown, là où elle éclaire son propos. Les
// octets, eux, ne sont pas renvoyés au modèle — les transmettre coûterait cher
// pour rien avec un modèle sans vision, et le rôle « tool » ne transporte que
// du texte chez la plupart des fournisseurs.
//
// Best-effort : un média qui ne peut pas être conservé est simplement laissé de
// côté, l'agent répondant alors à partir du texte du résultat. Le message
// d'origine est retourné tel quel s'il n'y a rien à stocker.
func (a *ChatAgent) storeToolMedia(ctx context.Context, tc llm.ToolCall, toolMsg llm.ToolMessage) llm.ToolMessage {
	if a.media == nil || len(toolMsg.Attachments()) == 0 {
		return toolMsg
	}

	identity, _ := port.MCPIdentityFromContext(ctx)
	sessionID, err := sessionIDFromIdentity(identity)
	if err != nil {
		slog.WarnContext(ctx, "média d'outil ignoré : session indéterminée", "name", tc.Name(), "session", identity.SessionID, "error", err)
		return toolMsg
	}

	content := toolMsg.Content()

	for _, attachment := range toolMsg.Attachments() {
		if attachment.Type() != llm.AttachmentTypeImage {
			// Seules les images ont un rendu naturel dans une réponse Markdown.
			continue
		}

		data, err := base64.StdEncoding.DecodeString(attachment.Data())
		if err != nil {
			slog.WarnContext(ctx, "média d'outil ignoré : contenu illisible", "name", tc.Name(), "error", err)
			continue
		}

		alt := toolMediaAlt(tc.Name())

		url, err := a.media.StoreToolMedia(ctx, sessionID, tc.Name(), attachment.MimeType(), alt, data)
		if err != nil {
			slog.WarnContext(ctx, "média d'outil ignoré : stockage impossible", "name", tc.Name(), "error", err)
			continue
		}

		slog.DebugContext(ctx, "média d'outil conservé", "name", tc.Name(), "mime_type", attachment.MimeType(), "url", url)
		content += "\n" + toolMediaInstruction(alt, url)
	}

	// Les pièces jointes sont volontairement abandonnées : leur contenu vit
	// désormais dans le store, et le texte porte l'adresse.
	return llm.NewToolMessage(tc.ID(), llm.NewToolResult(content))
}

// sessionIDFromIdentity résout la session de chat portée par le contexte. Les
// médias appartiennent à une session — c'est elle qui décide plus tard qui a
// le droit de les voir — donc un contexte sans identité interdit d'en
// conserver aucun.
func sessionIDFromIdentity(identity port.MCPIdentity) (model.SessionID, error) {
	if identity.SessionID == "" {
		return 0, fmt.Errorf("aucune identité MCP dans le contexte")
	}

	v, err := strconv.ParseUint(identity.SessionID, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("identifiant de session %q inexploitable: %w", identity.SessionID, err)
	}

	return model.SessionID(v), nil
}

// toolMediaAlt propose un texte alternatif pour un média produit par toolName.
// Le modèle reste libre de le reformuler : c'est lui qui connaît le fil de la
// conversation, donc la légende juste.
func toolMediaAlt(toolName string) string {
	return "Image renvoyée par l'outil " + toolName
}

// toolMediaInstruction est la ligne ajoutée au résultat d'outil pour porter
// l'adresse du média. Elle est explicitement impérative : sans consigne, un
// modèle a tendance à décrire l'existence d'une image plutôt qu'à l'afficher.
func toolMediaInstruction(alt string, url string) string {
	return fmt.Sprintf(
		"[Image disponible. Pour la montrer à l'utilisateur, insère exactement ce Markdown dans ta réponse, à l'endroit pertinent : ![%s](%s)]",
		alt, url,
	)
}

// sendOrCancel envoie chunk sur out, sauf si ctx est annulé entre-temps.
// Retourne false si l'envoi n'a pas eu lieu (ctx annulé) — signal pour
// l'appelant d'arrêter immédiatement, sans tenter d'envoi supplémentaire.
func sendOrCancel(ctx context.Context, out chan<- port.ChatChunk, chunk port.ChatChunk) bool {
	select {
	case out <- chunk:
		return true
	case <-ctx.Done():
		return false
	}
}

// Summarize condense les messages antérieurs (SPEC §Chat, point 11).
func (a *ChatAgent) Summarize(ctx context.Context, agent model.Agent, history []model.Message) (string, error) {
	// Le résumé porte sur les échanges, pas sur la mécanique d'outils : rejouer
	// les tours d'outils ici ne ferait qu'alourdir le contexte, et exposerait au
	// risque d'un tour dépareillé si la fenêtre à résumer coupe l'un d'eux.
	messages := toLLMMessages(ctx, agent.SystemPrompt, false, model.ConversationOnly(history))
	messages = append(messages, llm.NewMessage(llm.RoleUser, i18n.T(ctx, "prompt.summary")))

	resp, err := a.client.ChatCompletion(ctx, llm.WithMessages(messages...))
	if err != nil {
		return "", fmt.Errorf("génération du résumé: %w", err)
	}
	return resp.Message().Content(), nil
}

// DraftTicket génère un brouillon de ticket (titre + corps Markdown) à
// partir des échanges (SPEC §Handover, point 14). Si des modèles candidats
// sont fournis, l'agent choisit le plus adapté à la conversation et structure
// le corps selon son squelette — le nom retenu est retourné pour que
// l'appelant applique les tags du modèle à la création (cf.
// model.TicketPolicy.TagsFor).
func (a *ChatAgent) DraftTicket(ctx context.Context, agent model.Agent, history []model.Message, candidates []model.TicketTemplate) (title string, body string, templateName string, err error) {
	// Comme pour Summarize : le brouillon se rédige à partir des échanges, pas
	// du déroulé technique des appels d'outils.
	messages := toLLMMessages(ctx, agent.SystemPrompt, false, model.ConversationOnly(history))
	messages = append(messages, llm.NewMessage(llm.RoleUser, draftInstruction(ctx, candidates)))

	resp, err := a.client.ChatCompletion(ctx, llm.WithMessages(messages...))
	if err != nil {
		return "", "", "", fmt.Errorf("génération du brouillon de ticket: %w", err)
	}

	title, body, templateName = parseDraft(resp.Message().Content())
	// Seul le nom d'un candidat légitime est retenu : un nom inventé par le
	// modèle ne doit pas remonter jusqu'à la sélection des tags.
	if model.TemplateByName(candidates, templateName) == nil {
		templateName = ""
	}
	return title, body, templateName, nil
}

// formatMarkersNotice protège les marqueurs exploités par parseDraft : le
// prompt système impose une langue de réponse (cf. withLanguageDirective), et
// un modèle zélé traduirait « TITRE: » en « TITLE: » — le brouillon repartirait
// alors sans titre. La consigne ne cite que les marqueurs réellement attendus :
// mentionner MODELE: sans candidat inviterait le modèle à produire une ligne
// dont personne ne veut.
func formatMarkersNotice(ctx context.Context, markersID string) string {
	return i18n.T(ctx, "prompt.draft.markers", "Markers", i18n.T(ctx, markersID))
}

// draftInstruction construit l'instruction de rédaction du brouillon. Sans
// candidat, le format historique (titre + corps) est conservé ; avec
// candidats, l'agent doit d'abord choisir le modèle le plus adapté à la
// nature de la demande et annoncer son choix sur une ligne MODELE, exploitée
// par parseDraft.
func draftInstruction(ctx context.Context, candidates []model.TicketTemplate) string {
	var b strings.Builder
	b.WriteString(i18n.T(ctx, "prompt.draft.intro"))
	if len(candidates) > 0 {
		b.WriteString(i18n.T(ctx, "prompt.draft.templates_intro"))
		for _, t := range candidates {
			b.WriteString("\nMODELE « ")
			b.WriteString(t.Name)
			b.WriteString(" »")
			// Libellé et squelette sont repris dans la langue du demandeur : le
			// brouillon produit atterrit tel quel dans la modale de handover,
			// puis dans le ticket — il doit être rédigé dans la langue de la
			// conversation.
			label := t.Label.Resolve(ctx)
			if label != "" && label != t.Name {
				b.WriteString(" (")
				b.WriteString(label)
				b.WriteString(")")
			}
			b.WriteString(" :\n")
			b.WriteString(strings.TrimSpace(t.Body.Resolve(ctx)))
			b.WriteString("\n")
		}
		b.WriteString(i18n.T(ctx, "prompt.draft.format_with_template"))
		b.WriteString(formatMarkersNotice(ctx, "prompt.draft.markers_with_template"))
		return b.String()
	}
	b.WriteString(i18n.T(ctx, "prompt.draft.format_plain"))
	b.WriteString(formatMarkersNotice(ctx, "prompt.draft.markers_plain"))
	return b.String()
}

// withLanguageDirective complète le prompt système de l'agent par la langue
// de l'interlocuteur, telle que négociée pour la requête en cours
// (cf. internal/i18n) : sans elle, le modèle répond dans la langue de son
// prompt système — figé par la configuration — ou dans celle qu'il devine des
// échanges, alors que l'utilisateur a explicitement choisi la sienne.
//
// Trois précautions, parce qu'un prompt configuré contient très souvent une
// consigne de langue en dur (« réponds en français ») que la directive doit
// pouvoir contredire : elle est placée en dernier, séparée par un filet pour
// ne pas se fondre dans le paragraphe précédent, et son texte se déclare
// explicitement prioritaire sur toute indication antérieure. Elle est de plus
// rédigée dans la langue visée, ce qui la renforce encore.
//
// hasTools ajoute la réserve sur les appels d'outils : une consigne de réponse
// en espagnol pousse le modèle à interroger aussi ses outils en espagnol, ce
// qui fait manquer une base de connaissance rédigée dans une autre langue. La
// réserve n'est émise que si l'agent dispose effectivement d'outils — sinon
// elle ne ferait qu'ajouter du bruit au contexte.
//
// La directive s'applique même sans prompt système configuré.
func withLanguageDirective(ctx context.Context, systemPrompt string, hasTools bool) string {
	directive := i18n.T(ctx, "prompt.language")
	if hasTools {
		directive += " " + i18n.T(ctx, "prompt.tool_language")
	}
	if systemPrompt == "" {
		return directive
	}
	return systemPrompt + "\n\n---\n\n" + directive
}

// toLLMMessages reconstruit le contexte envoyé au modèle à partir de
// l'historique persisté, tours d'outils compris : un message d'appels devient
// un llm.ToolCallsMessage, un résultat un llm.ToolMessage — c'est ce rejeu qui
// permet à l'agent de se souvenir, aux tours suivants, de ce que ses outils ont
// retourné (et donc de citer ses sources plutôt que de nier avoir cherché).
//
// Les tours dépareillés sont écartés : un résultat sans son appel — ou un appel
// sans son résultat — viole l'invariant « une réponse par appel d'outil » des
// API de complétion et ferait échouer la requête. Le cas se produit dès que
// l'historique est tronqué au milieu d'un tour (cf. résumé de contexte,
// service.ChatService.llmContext).
func toLLMMessages(ctx context.Context, systemPrompt string, hasTools bool, history []model.Message) []llm.Message {
	messages := make([]llm.Message, 0, len(history)+1)
	if prompt := withLanguageDirective(ctx, systemPrompt, hasTools); prompt != "" {
		messages = append(messages, llm.NewMessage(llm.RoleSystem, prompt))
	}

	results := make(map[string]bool, len(history))
	for _, m := range history {
		if m.Role == model.MessageRoleTool && m.ToolCallID != "" {
			results[m.ToolCallID] = true
		}
	}

	emitted := make(map[string]bool, len(results))
	for _, m := range history {
		switch {
		case len(m.ToolCalls) > 0:
			calls := make([]llm.ToolCall, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				if !results[tc.ID] {
					continue
				}
				calls = append(calls, llm.NewToolCall(tc.ID, tc.Name, tc.Arguments))
				emitted[tc.ID] = true
			}
			if len(calls) > 0 {
				messages = append(messages, llm.NewToolCallsMessage(calls...))
			}
		case m.Role == model.MessageRoleTool:
			if !emitted[m.ToolCallID] {
				continue
			}
			messages = append(messages, llm.NewToolMessage(m.ToolCallID, llm.NewToolResult(m.Content)))
		default:
			messages = append(messages, toLLMMessage(ctx, m))
		}
	}
	return messages
}

// toLLMMessage projette un message de conversation, pièces jointes comprises.
//
// Trois traitements selon ce que le modèle peut faire du fichier : une image lui
// est transmise telle quelle (il la regarde), un fichier texte est inséré dans
// le corps du message (il le lit), et tout autre format n'est que mentionné —
// il n'en tirerait rien, mais doit savoir que l'utilisateur l'a fourni, sans
// quoi il redemanderait une information déjà jointe. Les fichiers trop
// volumineux retombent sur la mention, faute de contenu chargé
// (cf. service.ChatService.loadAttachmentData).
func toLLMMessage(ctx context.Context, m model.Message) llm.Message {
	role := toLLMRole(m.Role)
	if len(m.Attachments) == 0 {
		return llm.NewMessage(role, m.Content)
	}

	content := m.Content
	images := make([]llm.Attachment, 0, len(m.Attachments))

	for _, a := range m.Attachments {
		switch {
		case a.Kind() == model.AttachmentKindImage && len(a.Data) > 0:
			img, err := llm.NewImageAttachment(a.MimeType, base64.StdEncoding.EncodeToString(a.Data), false)
			if err != nil {
				// Format refusé par la validation du client (type MIME douteux) :
				// on retombe sur la mention plutôt que d'écarter le fichier en
				// silence.
				slog.WarnContext(ctx, "pièce jointe image refusée par le client LLM", "filename", a.Filename, "error", err)
				content = appendAttachmentMention(ctx, content, a)
				continue
			}
			images = append(images, img)
			// Mention *positive* : l'image accompagne bien le message. Y coller
			// la mention des fichiers non transmis reviendrait à dire au modèle,
			// dans le même message, que le contenu ne lui parvient pas — et il
			// croit le texte plutôt que ses yeux : il répond alors qu'il ne peut
			// pas voir l'image qu'il vient pourtant de recevoir.
			content += "\n\n" + i18n.T(ctx, "prompt.attachment_image", "Name", a.Filename)
		case a.Kind() == model.AttachmentKindText && len(a.Data) > 0:
			content += "\n\n" + i18n.T(ctx, "prompt.attachment_text",
				"Name", a.Filename, "Content", string(a.Data))
		default:
			content = appendAttachmentMention(ctx, content, a)
		}
	}

	if len(images) == 0 {
		return llm.NewMessage(role, content)
	}
	return llm.NewMultimodalMessage(role, content, images...)
}

// appendAttachmentMention signale au modèle l'existence d'un fichier joint dont
// il ne reçoit pas le contenu (ou qu'il reçoit à part, pour une image).
func appendAttachmentMention(ctx context.Context, content string, a model.MessageAttachment) string {
	return content + "\n\n" + i18n.T(ctx, "prompt.attachment_mention",
		"Name", a.Filename, "Type", a.MimeType, "Size", model.HumanSize(a.Size))
}

func toLLMRole(role model.MessageRole) llm.Role {
	switch role {
	case model.MessageRoleAssistant:
		return llm.RoleAssistant
	case model.MessageRoleSystem, model.MessageRoleSummary:
		return llm.RoleSystem
	default:
		return llm.RoleUser
	}
}

// parseDraft extrait le modèle choisi (ligne MODELE, optionnelle), le titre
// et le corps de la réponse formatée du LLM. En cas de format inattendu, le
// corps complet est conservé et le titre est laissé vide — l'utilisateur
// édite de toute façon le brouillon avant soumission (SPEC §Edge Cases :
// échec de génération du brouillon → brouillon vide éditable).
func parseDraft(content string) (title string, body string, templateName string) {
	const templatePrefix = "MODELE:"
	const titlePrefix = "TITRE:"
	const sep = "\n---\n"

	trimmed := strings.TrimSpace(content)
	if rest, ok := strings.CutPrefix(trimmed, templatePrefix); ok {
		line, remainder, _ := strings.Cut(rest, "\n")
		templateName = strings.TrimSpace(line)
		trimmed = strings.TrimSpace(remainder)
	}

	if !strings.HasPrefix(trimmed, titlePrefix) {
		return "", trimmed, templateName
	}

	parts := strings.SplitN(trimmed, sep, 2)
	firstLine, rest := parts[0], ""
	if len(parts) == 2 {
		rest = parts[1]
	}

	title = strings.TrimSpace(strings.TrimPrefix(firstLine, titlePrefix))
	body = strings.TrimSpace(rest)
	return title, body, templateName
}
