package llm

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bornholm/genai/llm"
	"github.com/revrost/go-openrouter"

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
		return a.streamPlain(ctx, messages, agent.MaxCompletionTokens, agent.ReasoningEffort, agent.ExtraFields)
	}

	tools, err := a.toolsForSession(ctx, agent.MCPServers)
	if err != nil {
		return nil, fmt.Errorf("connexion aux serveurs MCP: %w", err)
	}
	return a.streamWithTools(ctx, messages, tools, toolLoopLimits{
		maxCompletionTokens: agent.MaxCompletionTokens,
		maxIterations:       agent.MaxSequentialToolCalls,
		toolTimeout:         agent.ToolTimeout,
		maxToolResultBytes:  agent.MaxToolResultBytes,
		maxToolContextBytes: agent.MaxToolContextBytes,
		reasoningEffort:     agent.ReasoningEffort,
		extraFields:         agent.ExtraFields,
	})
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

// extraFieldsOpt retourne l'option injectant les champs supplémentaires de
// l'agent dans le corps de la requête, ou une option neutre si l'agent n'en
// déclare pas. Ces champs accompagnent *toutes* les complétions de l'agent
// (chat, boucle d'outils, conclusion, résumé, brouillon de ticket) : un
// paramètre de routage comme le `cost_tier` de l'auto-router d'OpenRouter n'a
// de sens que s'il vaut aussi pour les requêtes que l'utilisateur ne voit pas.
func extraFieldsOpt(fields map[string]any) llm.ChatCompletionOptionFunc {
	if len(fields) == 0 {
		return func(*llm.ChatCompletionOptions) {}
	}
	return llm.WithExtraFields(fields)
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

func (a *ChatAgent) streamPlain(ctx context.Context, messages []llm.Message, maxCompletionTokens int, reasoningEffort string, extraFields map[string]any) (<-chan port.ChatChunk, error) {
	stream, err := a.client.ChatCompletionStream(ctx, llm.WithMessages(messages...), llm.WithMaxCompletionTokens(maxCompletionTokens), reasoningOpt(reasoningEffort), extraFieldsOpt(extraFields))
	if err != nil {
		return nil, fmt.Errorf("démarrage du streaming LLM: %w", explainedByProvider(err))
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
					case out <- port.ChatChunk{Err: explainedByProvider(err)}:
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

// concludeMargin est le temps réservé, sur le budget de génération, pour que
// l'agent formule sa réponse une fois la boucle d'outils close. Sans cette
// réserve, une boucle d'outils gourmande consomme tout le budget puis meurt
// sèchement à la deadline : le travail des outils est perdu et l'utilisateur
// n'obtient rien. Elle est plafonnée au quart du budget restant, pour rester
// sensée quand le timeout de génération est court (tests, petites instances).
const concludeMargin = 20 * time.Second

// minConclusionTokens est le budget de complétion garanti à la réponse finale,
// quand bien même l'agent serait configuré plus bas.
//
// max_completion_tokens est réglé pour des réponses de chat brèves, sur un
// contexte court. La conclusion arrive dans la situation inverse : contexte
// gonflé par les résultats d'outils, et — sur un modèle à raisonnement — un
// budget partagé entre le raisonnement et le texte. Un plafond serré y est
// intégralement consommé par le premier, et le modèle rend une réponse vide
// après avoir pourtant tout collecté. On ne laisse donc pas la conclusion sous
// ce plancher : c'est le seul moment où le modèle doit impérativement écrire
// pour l'utilisateur.
const minConclusionTokens = 2048

// conclusionTokens retourne le budget de complétion de la réponse finale : le
// plafond configuré, relevé au plancher s'il est plus bas.
func conclusionTokens(maxCompletionTokens int) int {
	if maxCompletionTokens < minConclusionTokens {
		return minConclusionTokens
	}
	return maxCompletionTokens
}

// conclusionMargin calcule la réserve de conclusion effective pour ce
// contexte. 0 si le contexte n'a pas de deadline : rien à réserver.
func conclusionMargin(ctx context.Context) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0
	}
	margin := concludeMargin
	if quarter := time.Until(deadline) / 4; quarter < margin {
		margin = quarter
	}
	return margin
}

// deadlineWithin indique qu'il reste moins de margin avant l'expiration du
// contexte — signal d'arrêt de la boucle d'outils au profit de la conclusion.
func deadlineWithin(ctx context.Context, margin time.Duration) bool {
	if margin <= 0 {
		return false
	}
	deadline, ok := ctx.Deadline()
	return ok && time.Until(deadline) <= margin
}

// logCompletionFailure journalise l'échec d'une complétion avec la taille et la
// composition du contexte envoyé.
//
// Sans ces chiffres, une erreur de fournisseur est indiagnosticable depuis les
// logs : un « 400 » d'OpenRouter recouvre aussi bien un contexte qui déborde la
// fenêtre du backend qu'une requête mal formée, et rien ne permet de trancher a
// posteriori. approx_tokens est une estimation grossière (4 octets par token),
// suffisante pour situer le contexte par rapport à la fenêtre d'un modèle.
func logCompletionFailure(ctx context.Context, msg string, err error, messages []llm.Message, iteration int) {
	var totalBytes, toolBytes, toolMessages, toolCalls int
	for _, m := range messages {
		totalBytes += len(m.Content())
		if m.Role() == llm.RoleTool {
			toolMessages++
			toolBytes += len(m.Content())
		}
		if tcm, ok := m.(llm.ToolCallsMessage); ok {
			toolCalls += len(tcm.ToolCalls())
		}
	}
	attrs := []any{
		"error", err,
		"iteration", iteration,
		"messages", len(messages),
		"bytes", totalBytes,
		"approx_tokens", totalBytes / 4,
		"tool_messages", toolMessages,
		"tool_bytes", toolBytes,
		"tool_calls", toolCalls,
	}
	slog.ErrorContext(ctx, msg, append(attrs, providerErrorAttrs(err)...)...)
}

// maxProviderErrorDetail borne ce qu'on recopie du corps d'erreur d'un
// fournisseur : il peut contenir un écho du prompt, qu'on ne veut ni voir
// remplir les journaux ni y accumuler du contenu utilisateur.
const maxProviderErrorDetail = 2000

// maxReasoningLogBytes borne l'extrait de raisonnement recopié dans les
// journaux lorsqu'une complétion ne rend aucun contenu. Le raisonnement porte
// des éléments de la conversation : on en journalise assez pour diagnostiquer,
// pas assez pour en faire une copie du fil.
const maxReasoningLogBytes = 500

// providerErrorAttrs extrait d'une erreur OpenRouter ce que son message masque.
//
// APIError.Error() ne rend que le message du fournisseur en aval — souvent le
// laconique « Backend request failed with status 400 » — alors que la structure
// porte aussi les métadonnées d'OpenRouter (nom du backend réellement routé,
// corps brut de sa réponse). C'est là que se trouve la cause réelle d'un rejet,
// et sans elle un 400 reste indiagnosticable.
func providerErrorAttrs(err error) []any {
	var apiErr *openrouter.APIError
	if !errors.As(err, &apiErr) {
		return nil
	}

	attrs := []any{"provider_status", apiErr.HTTPStatusCode, "provider_code", apiErr.Code}
	if apiErr.Metadata != nil {
		attrs = append(attrs, "provider_metadata", truncateUTF8(fmt.Sprint(*apiErr.Metadata), maxProviderErrorDetail))
	}
	if apiErr.ProviderError != nil {
		attrs = append(attrs, "provider_error", truncateUTF8(fmt.Sprint(*apiErr.ProviderError), maxProviderErrorDetail))
	}
	return attrs
}

// logEmptyCompletion journalise une complétion sans contenu, avec ce qui
// permet d'en identifier la cause a posteriori : un nombre de tokens de
// complétion collé au plafond configuré désigne un budget entièrement
// consommé par le raisonnement, un compte nul un refus ou une erreur muette
// du fournisseur.
func logEmptyCompletion(ctx context.Context, msg string, resp llm.ChatCompletionResponse, iteration int) {
	// tool_calls distingue les deux causes d'un contenu vide : le modèle qui
	// n'a rien à dire, et celui qui a préféré rappeler un outil — ce dernier
	// cas n'est pas une réponse vide mais un refus de conclure.
	reasoning := respReasoning(resp)
	attrs := []any{
		"iteration", iteration,
		"reasoning_len", len(reasoning),
		"tool_calls", len(resp.ToolCalls()),
	}
	// Un extrait du raisonnement, borné : c'est lui qui dit si le modèle a
	// réellement peu produit, ou s'il a rédigé sa réponse dans ce canal en
	// laissant le contenu vide — deux causes que les seuls compteurs ne
	// distinguent pas.
	if reasoning != "" {
		attrs = append(attrs, "reasoning_head", truncateUTF8(reasoning, maxReasoningLogBytes))
	}
	if usage := resp.Usage(); usage != nil {
		attrs = append(attrs, "completion_tokens", usage.CompletionTokens(), "prompt_tokens", usage.PromptTokens())
	}
	slog.WarnContext(ctx, msg, attrs...)
}

// conclusionAttempt est une variante de la complétion de conclusion, tentée
// lorsque la précédente n'a rien produit. label sert aux journaux.
type conclusionAttempt struct {
	label string
	opts  []llm.ChatCompletionOptionFunc
}

// Libellés des variantes de conclusion, qui servent aussi à les réordonner
// selon le symptôme observé (cf. orderFallbacks).
const (
	attemptTextualInstruction = "consigne textuelle"
	attemptToolsForbidden     = "outils interdits"
	attemptReasoningDisabled  = "raisonnement désactivé"
)

// conclusionAttempts énumère les façons de demander la réponse finale — de la
// moins intrusive à la plus contraignante. Chacune répond à un comportement
// observé en production, où un contenu vide n'a jamais la même cause :
//
//  1. consigne textuelle seule : le cas normal. Interdire les outils au niveau
//     du protocole dès ce stade ferait fuiter du balisage d'appel d'outil dans
//     le texte chez certains modèles ;
//  2. outils interdits : le modèle a ignoré la consigne et redemandé un outil
//     (contenu vide + ToolCalls) — il n'est pas muet, il n'a pas essayé de
//     répondre ;
//  3. raisonnement désactivé : le modèle a rédigé sa réponse dans son canal de
//     raisonnement et laissé le contenu vide (mesuré avec mimo-v2.5 : le
//     raisonnement portait la réponse attendue, mot pour mot). Lui retirer ce
//     canal est alors le seul moyen d'obtenir du texte.
//
// L'ordre des deux replis n'est pas figé : orderFallbacks place en tête celui
// que le symptôme désigne. Chaque variante coûte une complétion — de l'ordre de
// 40 secondes en production —, donc en essayer une pour rien se voit.
func conclusionAttempts(messages []llm.Message, tools []llm.Tool, budget int, reasoningEffort string, extraFields map[string]any) []conclusionAttempt {
	base := []llm.ChatCompletionOptionFunc{
		llm.WithMessages(messages...),
		llm.WithTools(tools...),
		llm.WithMaxCompletionTokens(budget),
		extraFieldsOpt(extraFields),
	}
	with := func(extra ...llm.ChatCompletionOptionFunc) []llm.ChatCompletionOptionFunc {
		opts := make([]llm.ChatCompletionOptionFunc, 0, len(base)+len(extra))
		opts = append(opts, base...)
		return append(opts, extra...)
	}

	disabled := false
	return []conclusionAttempt{
		{attemptTextualInstruction, with(reasoningOpt(reasoningEffort))},
		{attemptToolsForbidden, with(llm.WithToolChoice(llm.ToolChoiceNone), reasoningOpt(reasoningEffort))},
		{attemptReasoningDisabled, with(llm.WithToolChoice(llm.ToolChoiceNone), llm.WithReasoning(&llm.ReasoningOptions{Enabled: &disabled}))},
	}
}

// orderFallbacks remonte en tête des variantes restantes celle que le symptôme
// du contenu vide désigne : un appel d'outil trahit un refus de conclure, un
// raisonnement livré seul trahit un canal de raisonnement qui a absorbé la
// réponse. Les autres variantes restent tentées ensuite — on ne fait que leur
// éviter de passer en premier pour rien, une complétion inutile se payant en
// dizaines de secondes d'attente pour l'utilisateur.
func orderFallbacks(rest []conclusionAttempt, resp llm.ChatCompletionResponse) {
	want := attemptToolsForbidden
	if len(resp.ToolCalls()) == 0 && respReasoning(resp) != "" {
		want = attemptReasoningDisabled
	}
	for i := range rest {
		if rest[i].label == want {
			rest[0], rest[i] = rest[i], rest[0]
			return
		}
	}
}

// toolLoopLimits regroupe les bornes appliquées à une boucle d'outils. Elles
// proviennent toutes de la configuration de l'agent (cf. model.Agent) et sont
// passées ensemble plutôt qu'en paramètres positionnels : elles se ressemblent
// trop pour qu'un ordre d'appel reste sûr.
type toolLoopLimits struct {
	maxCompletionTokens int
	maxIterations       int
	toolTimeout         time.Duration
	maxToolResultBytes  int
	maxToolContextBytes int
	reasoningEffort     string
	// extraFields accompagne chaque complétion de la boucle, y compris celles
	// de conclusion (cf. extraFieldsOpt).
	extraFields map[string]any
}

// streamWithTools résout les appels d'outils par itérations successives de
// complétion non streamée (cf. StreamReply), puis livre la réponse finale en
// un seul fragment de contenu suivi du fragment Done.
//
// La boucle est close par trois conditions, toutes traitées de la même façon —
// une dernière complétion précédée d'une consigne de conclusion (cf.
// forceAnswerInstruction), l'agent devant répondre à partir du contexte déjà
// collecté plutôt que de continuer :
//   - maxIterations, le plafond d'allers-retours outil↔LLM enchaînés ;
//   - la deadline du contexte approchant (cf. concludeMargin) — un agent qui
//     enchaîne les recherches ne doit pas se faire couper sans rien rendre ;
//   - une réponse vide du modèle, qui sans cela remonterait au handler comme
//     une génération réussie sans contenu (encart « aucune réponse produite »
//     trompeur, et aucune trace côté serveur).
func (a *ChatAgent) streamWithTools(ctx context.Context, messages []llm.Message, tools []llm.Tool, limits toolLoopLimits) (<-chan port.ChatChunk, error) {
	maxCompletionTokens, maxIterations := limits.maxCompletionTokens, limits.maxIterations
	toolTimeout, reasoningEffort := limits.toolTimeout, limits.reasoningEffort

	out := make(chan port.ChatChunk)
	go func() {
		defer close(out)

		margin := conclusionMargin(ctx)
		// Raison de sortie de boucle, journalisée avec la conclusion : c'est
		// elle qui distingue, dans les logs de production, un agent qui tourne
		// en rond d'un agent coupé par le temps ou d'un modèle muet.
		closeReason := "plafond d'appels d'outils atteint"
		iterations := 0
		// Cumul des résultats d'outils déjà injectés dans le contexte : c'est
		// lui, et non la taille d'un appel isolé, qui finit par saturer la
		// fenêtre du modèle.
		toolContextBytes := 0

		for i := 0; i < maxIterations; i++ {
			iterations = i
			if deadlineWithin(ctx, margin) {
				closeReason = "budget de génération bientôt épuisé"
				break
			}
			if limits.maxToolContextBytes > 0 && toolContextBytes >= limits.maxToolContextBytes {
				closeReason = "budget de contexte d'outils épuisé"
				break
			}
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
				extraFieldsOpt(limits.extraFields),
			)
			if err != nil {
				logCompletionFailure(ctx, "échec d'une complétion de la boucle d'outils", err, messages, i)
				sendOrCancel(ctx, out, port.ChatChunk{Err: fmt.Errorf("complétion LLM avec outils: %w", explainedByProvider(err))})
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
				content := resp.Message().Content()
				if strings.TrimSpace(content) == "" {
					// Le modèle a rendu la main sans rien dire : typiquement un
					// budget de complétion entièrement consommé par le
					// raisonnement. Une consigne de conclusion explicite lui
					// donne une seconde chance, plutôt que de livrer un
					// contenu vide au handler.
					logEmptyCompletion(ctx, "réponse vide du modèle dans la boucle d'outils", resp, i)
					closeReason = "réponse vide du modèle"
					break
				}
				if !sendOrCancel(ctx, out, port.ChatChunk{Stage: port.StageGenerating}) {
					return
				}
				if !sendOrCancel(ctx, out, port.ChatChunk{Content: content}) {
					return
				}
				sendOrCancel(ctx, out, port.ChatChunk{Done: true})
				return
			}

			messages = append(messages, llm.NewToolCallsMessage(toolCalls...))
			turn := []model.Message{toolCallsRecord(toolCalls)}
			for _, tc := range toolCalls {
				toolMsg, ok := a.runToolCall(ctx, out, tc, tools, toolTimeout, limits.maxToolResultBytes)
				if !ok {
					// ctx annulé pendant l'envoi d'un fragment : on arrête.
					return
				}
				messages = append(messages, toolMsg)
				toolContextBytes += len(toolMsg.Content())
				turn = append(turn, toolResultRecord(tc, toolMsg))
			}
			// Le tour est complet (chaque appel a son résultat) : on le remonte
			// pour persistance, afin qu'il soit rejoué dans le contexte des
			// tours suivants (cf. port.ChatChunk.ToolTurn).
			if !sendOrCancel(ctx, out, port.ChatChunk{ToolTurn: turn}) {
				return
			}
		}

		// Boucle close sans réponse : on réécrit l'historique en y injectant une
		// consigne de conclusion, puis on laisse l'agent formuler sa réponse
		// (dégradée si besoin) à partir de ce qu'il a collecté. La consigne est
		// d'abord textuelle : interdire les outils au niveau du protocole
		// (ToolChoiceNone) fait fuiter du balisage d'appel d'outil dans le texte
		// chez certains modèles. Un modèle qui ignore la consigne et rappelle un
		// outil déclenche le repli, plus bas.
		conclusionBudget := conclusionTokens(maxCompletionTokens)
		slog.WarnContext(ctx, "boucle d'outils close sans réponse, consigne de conclusion injectée",
			"reason", closeReason, "iterations", iterations, "max_iterations", maxIterations,
			"completion_tokens", conclusionBudget, "tool_bytes", toolContextBytes)
		if !sendOrCancel(ctx, out, port.ChatChunk{Stage: port.StageGenerating}) {
			return
		}
		messages = append(messages, llm.NewMessage(llm.RoleUser, forceAnswerInstruction(ctx)))

		var content string
		attempts := conclusionAttempts(messages, tools, conclusionBudget, reasoningEffort, limits.extraFields)
		for i, attempt := range attempts {
			resp, err := a.client.ChatCompletion(ctx, attempt.opts...)
			if err != nil {
				logCompletionFailure(ctx, "échec d'une complétion de conclusion ("+attempt.label+")", err, messages, iterations)
				sendOrCancel(ctx, out, port.ChatChunk{Err: fmt.Errorf("réponse finale après clôture de la boucle d'outils (%s, %s): %w", closeReason, attempt.label, explainedByProvider(err))})
				return
			}
			if reasoning := respReasoning(resp); reasoning != "" {
				if !sendOrCancel(ctx, out, port.ChatChunk{Reasoning: reasoning}) {
					return
				}
			}
			content = resp.Message().Content()
			if strings.TrimSpace(content) != "" {
				break
			}
			logEmptyCompletion(ctx, "conclusion sans contenu ("+attempt.label+")", resp, iterations)
			// Le symptôme de cet échec désigne le repli à tenter en premier.
			if i+1 < len(attempts) {
				orderFallbacks(attempts[i+1:], resp)
			}
		}

		if strings.TrimSpace(content) == "" {
			// Aucune variante n'a rien tiré du modèle : c'est un échec, pas une
			// réponse. Le signaler comme tel donne à l'utilisateur un message
			// juste, et au serveur une trace exploitable (cf.
			// handler.StreamReply, qui ne peut pas distinguer ce cas d'une
			// génération réussie muette).
			sendOrCancel(ctx, out, port.ChatChunk{Err: fmt.Errorf("le modèle n'a produit aucune réponse après clôture de la boucle d'outils (%s)", closeReason)})
			return
		}
		if !sendOrCancel(ctx, out, port.ChatChunk{Content: content}) {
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
// maxResultBytes borne le texte réinjecté dans le contexte du modèle (0 ou
// négatif ⇒ aucune borne) : c'est ce qui empêche un serveur MCP verbeux de
// remplir la fenêtre à lui seul (cf. truncateToolResult).
//
// Retourne ok=false uniquement si ctx a été annulé pendant l'émission d'un
// fragment — signal pour l'appelant d'arrêter immédiatement.
func (a *ChatAgent) runToolCall(ctx context.Context, out chan<- port.ChatChunk, tc llm.ToolCall, tools []llm.Tool, toolTimeout time.Duration, maxResultBytes int) (llm.ToolMessage, bool) {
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

	// Troncature avant le stockage des médias : celui-ci ajoute en fin de
	// résultat les adresses auxquelles les images sont servies, qu'une coupe
	// postérieure emporterait.
	toolMsg = truncateToolResult(ctx, tc, toolMsg, maxResultBytes)
	toolMsg = a.storeToolMedia(ctx, tc, toolMsg)

	sendOrCancel(ctx, out, port.ChatChunk{Tool: &port.ToolActivity{Name: tc.Name(), Phase: port.ToolPhaseEnd, DurationMS: durationMS}})
	return toolMsg, true
}

// truncateToolResult borne le texte d'un résultat d'outil à limit octets.
//
// Sans cette borne, quelques appels à un serveur MCP verbeux (une recherche qui
// rend des fichiers entiers) suffisent à saturer la fenêtre du modèle : les
// résultats y évincent alors la réponse elle-même, et l'agent conclut à vide
// après avoir tout collecté. La coupe est annoncée au modèle plutôt que
// silencieuse — il doit pouvoir affiner sa requête, et surtout ne pas prendre
// un extrait tronqué pour un extrait complet.
//
// Les pièces jointes du résultat sont préservées : leur poids ne pèse pas sur
// le contexte (cf. storeToolMedia, qui les remplace par des adresses).
func truncateToolResult(ctx context.Context, tc llm.ToolCall, toolMsg llm.ToolMessage, limit int) llm.ToolMessage {
	content := toolMsg.Content()
	if limit <= 0 || len(content) <= limit {
		return toolMsg
	}

	kept := truncateUTF8(content, limit)
	slog.WarnContext(ctx, "résultat d'outil tronqué", "name", tc.Name(), "size", len(content), "kept", len(kept), "limit", limit)

	notice := i18n.T(ctx, "prompt.tool_result_truncated", "Kept", len(kept), "Total", len(content))
	return llm.NewToolMessage(tc.ID(), llm.NewToolResult(kept+"\n"+notice, toolMsg.Attachments()...))
}

// truncateUTF8 coupe s à limit octets au plus, sur une frontière de rune — une
// coupe à l'octet près produirait une chaîne invalide, que certains providers
// rejettent.
func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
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

	resp, err := a.client.ChatCompletion(ctx, llm.WithMessages(messages...), extraFieldsOpt(agent.ExtraFields))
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

	resp, err := a.client.ChatCompletion(ctx, llm.WithMessages(messages...), extraFieldsOpt(agent.ExtraFields))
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
