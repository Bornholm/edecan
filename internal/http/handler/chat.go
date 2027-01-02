package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/core/service"
	"edecan/internal/http/view/component"
	"edecan/internal/http/view/page"
	"edecan/internal/i18n"
)

// resumeGraceDelay borne l'attente d'une génération encore inscrite au registre
// lorsqu'un flux SSE se rouvre sur la même session : le temps qu'elle finisse
// de persister sa réponse, pas davantage. Au-delà, on considère qu'un autre
// client la consomme toujours et on ouvre le nouveau flux comme avant — la
// génération restante sera supplantée par l'inscription au registre.
const resumeGraceDelay = 2 * time.Second

func parseSessionID(s string) (model.SessionID, error) {
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, err
	}
	return model.SessionID(v), nil
}

func buildSessionEntries(ctx context.Context, sessions []*model.Session, activeID string) []page.SessionEntry {
	now := time.Now()
	entries := make([]page.SessionEntry, 0, len(sessions))
	for _, s := range sessions {
		entries = append(entries, buildSessionEntry(ctx, now, s, activeID))
	}
	return entries
}

func buildSessionEntry(ctx context.Context, now time.Time, s *model.Session, activeID string) page.SessionEntry {
	idStr := strconv.FormatUint(uint64(s.ID), 10)
	entry := page.SessionEntry{
		ID:       idStr,
		Title:    s.DisplayTitle(),
		Untitled: s.Title == "",
		Active:   idStr == activeID,
		Period:   i18n.T(ctx, period(now, s.UpdatedAt)),
		When:     formatWhen(ctx, now, s.UpdatedAt),
		WhenFull: formatDateTime(ctx, s.UpdatedAt),
		WhenISO:  s.UpdatedAt.UTC().Format(time.RFC3339),
		Started:  formatDateTime(ctx, s.CreatedAt),
	}
	if s.ConvertedTicketRef != nil {
		entry.TicketRef = string(*s.ConvertedTicketRef)
	}
	return entry
}

// buildMessageProps projette l'historique en bulles de conversation. Les tours
// d'outils sont écartés : ils sont persistés pour la mémoire de l'agent, pas
// pour être lus (un message d'appels n'a d'ailleurs aucun contenu à afficher).
//
// editable ouvre l'action « Modifier » sur les messages de l'utilisateur — elle
// rembobine la conversation, ce qui est refusé sur une session déjà convertie
// en ticket (cf. ChatService.EditUserMessage, qui reste l'autorité).
func buildMessageProps(ctx context.Context, messages []*model.Message, slug, sessionID string, editable bool) []component.ChatMessageProps {
	props := make([]component.ChatMessageProps, 0, len(messages))
	for _, m := range messages {
		if m.IsToolTurn() {
			continue
		}
		p := component.ChatMessageProps{
			Role:        string(m.Role),
			Content:     m.Content,
			Reasoning:   m.Reasoning,
			Timestamp:   formatTime(ctx, m.CreatedAt),
			Attachments: attachmentChips(m.Attachments),
		}
		if editable && m.Role == model.MessageRoleUser {
			p.Href = messageHref(slug, sessionID, m.ID)
		}
		props = append(props, p)
	}
	return props
}

// ChatHome affiche la liste des sessions du projet, sans session
// sélectionnée (SPEC §Chat, points 8-9).
func (h *Handlers) ChatHome(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user := currentUser(r)
	ctx := r.Context()

	project, role, err := h.projectAndRole(ctx, slug, user)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	sessions, err := h.ChatService.ListSessions(ctx, project.ID, user.ID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	activeTicketCount, ticketCountPending := h.ticketBadge(project, user, role)

	render(w, r, page.Chat(page.ChatProps{
		ProjectSlug:        slug,
		ProjectName:        project.Name,
		UserDisplayName:    user.DisplayName,
		UserRoleLabel:      userRoleLabel(ctx, role, project.Name),
		Projects:           h.projectOptions(user),
		Sessions:           buildSessionEntries(ctx, sessions, ""),
		HasTickets:         project.HasTicketBackend(),
		HasHomepage:        h.hasHomepage(project, user),
		ActiveTicketCount:  activeTicketCount,
		TicketCountPending: ticketCountPending,
	}))
}

// NewSession démarre une nouvelle session de chat (SPEC §Chat, point 8 :
// plusieurs sessions parallèles par User et par projet).
func (h *Handlers) NewSession(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user := currentUser(r)
	ctx := r.Context()

	project, _, err := h.projectAndRole(ctx, slug, user)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	sess, err := h.ChatService.StartSession(ctx, project.ID, user.ID, "")
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/projects/%s/chat/%d", slug, sess.ID), http.StatusSeeOther)
}

// DeleteSession supprime définitivement une session et son historique — une
// session déjà convertie en ticket ne peut pas être supprimée (cf.
// ChatService.DeleteSession).
func (h *Handlers) DeleteSession(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	sessionID, err := parseSessionID(sessionIDStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	if err := h.ChatService.DeleteSession(ctx, sessionID, user.ID); err != nil {
		if errors.Is(err, service.ErrSessionHasTicket) {
			http.Error(w, i18n.T(ctx, "chat.session_has_ticket"), http.StatusConflict)
			return
		}
		writeServiceError(w, r, err)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/projects/%s/chat", slug), http.StatusSeeOther)
}

// SessionView affiche une session de chat et son historique
// (SPEC §Chat, point 9 : reprise de session).
func (h *Handlers) SessionView(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	project, role, err := h.projectAndRole(ctx, slug, user)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	sessionID, err := parseSessionID(sessionIDStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess, err := h.ChatService.GetSession(ctx, sessionID, user.ID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if sess.ProjectID != project.ID {
		http.NotFound(w, r)
		return
	}

	messages, err := h.ChatService.ListMessages(ctx, sessionID, user.ID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	sessions, err := h.ChatService.ListSessions(ctx, project.ID, user.ID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	activeTicketCount, ticketCountPending := h.ticketBadge(project, user, role)

	entries := buildSessionEntries(ctx, sessions, sessionIDStr)
	var current page.SessionEntry
	for _, e := range entries {
		if e.ID == sessionIDStr {
			current = e
		}
	}

	props := page.ChatProps{
		ProjectSlug:        slug,
		ProjectName:        project.Name,
		UserDisplayName:    user.DisplayName,
		UserRoleLabel:      userRoleLabel(ctx, role, project.Name),
		Projects:           h.projectOptions(user),
		Sessions:           entries,
		HasTickets:         project.HasTicketBackend(),
		HasHomepage:        h.hasHomepage(project, user),
		ActiveTicketCount:  activeTicketCount,
		TicketCountPending: ticketCountPending,
		CanReport:          h.ReportService != nil,
		CanAttach:          h.ChatService.AttachmentsEnabled(),
		AttachLimits:       attachLimits(ctx),
		CurrentSession:     &current,
		Messages:           buildMessageProps(ctx, messages, slug, sessionIDStr, current.TicketRef == ""),
	}
	if boosted(w, r) {
		render(w, r, page.ChatContent(props))
		return
	}
	render(w, r, page.Chat(props))
}

// boosted indique si la requête vient d'un lien du rail, qui n'attend que le
// contenu à remplacer (cf. page.ChatContent), et pose les en-têtes de cette
// réponse partielle.
func boosted(w http.ResponseWriter, r *http.Request) bool {
	h := w.Header()
	// La même adresse a deux représentations. Sans Vary, un retour en arrière
	// pourrait afficher le fragment mis en cache à la place de la page.
	// Cookie : le contenu gardé un instant par le navigateur ne vaut que pour la
	// connexion qui l'a obtenu.
	h.Add("Vary", "HX-Boosted, Cookie")
	if r.Header.Get("HX-Boosted") != "true" {
		return false
	}
	h.Set("X-Edc-Fragment", "content")
	h.Set("Cache-Control", "no-store")
	// Demandée au survol du lien, la réponse sert au clic qui suit ; au delà de
	// quelques secondes, elle est considérée périmée.
	if r.Header.Get("X-Edc-Prefetch") != "" {
		h.Set("Cache-Control", "private, max-age=5")
	}
	return true
}

// PostMessage persiste le message User et retourne le fragment HTMX :
// le message rendu, suivi du placeholder qui ouvrira la connexion SSE de
// la réponse de l'agent (SPEC §Chat, points 6-7).
func (h *Handlers) PostMessage(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	sessionID, err := parseSessionID(sessionIDStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Le composer envoie en multipart dès qu'il peut porter des fichiers ; une
	// requête ordinaire (urlencoded) traverse la même lecture sans dommage,
	// ParseMultipartForm retombant alors sur le corps de formulaire classique.
	files, cleanup, err := h.formAttachments(w, r)
	if errors.Is(err, errTooManyFiles) {
		writeChatNotice(w, r, attachLimits(ctx).TooMany)
		return
	}
	if err != nil {
		writeChatNotice(w, r, attachLimits(ctx).TooLarge)
		return
	}
	defer cleanup()

	content := strings.TrimSpace(r.FormValue("content"))
	// Un envoi réduit à des fichiers est légitime — « voici la capture » se
	// passe de commentaire. Seul un message vide de tout est refusé.
	if content == "" && len(files) == 0 {
		http.Error(w, i18n.T(ctx, "chat.empty_message"), http.StatusBadRequest)
		return
	}

	msg, err := h.ChatService.PostUserMessage(ctx, sessionID, user.ID, content, files...)
	if err != nil {
		if errors.Is(err, service.ErrAttachmentsUnavailable) {
			writeChatNotice(w, r, i18n.T(ctx, "chat.attachments_unavailable"))
			return
		}
		writeServiceError(w, r, err)
		return
	}

	// Distingue l'envoi des refus, qui répondent aussi un encart à afficher : la
	// saisie n'est vidée que dans ce cas (cf. app.js, module composer).
	w.Header().Set("X-Edc-Sent", "1")
	refreshSessionList(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	userProps := component.ChatMessageProps{
		Role:        "user",
		Content:     msg.Content,
		Timestamp:   formatTime(ctx, msg.CreatedAt),
		Attachments: attachmentChips(msg.Attachments),
		// Le message tout juste envoyé est rééditable comme les autres : sans
		// cela, l'action n'apparaîtrait qu'au rechargement de la page — alors
		// que c'est précisément là qu'une faute de frappe se remarque.
		Href: messageHref(slug, sessionIDStr, msg.ID),
	}
	// Sauf en session déjà convertie en ticket, où la réédition est refusée
	// (cf. ChatService.EditUserMessage).
	if sess, err := h.ChatService.GetSession(ctx, sessionID, user.ID); err == nil && sess.HasBeenConvertedToTicket() {
		userProps.Href = ""
	}
	if err := component.ChatMessage(userProps).Render(ctx, w); err != nil {
		h.Logger.ErrorContext(ctx, "rendu du message", "error", err)
		return
	}
	if err := page.AssistantStreamPlaceholder(slug, sessionIDStr).Render(ctx, w); err != nil {
		h.Logger.ErrorContext(ctx, "rendu du placeholder de streaming", "error", err)
	}
}

// writeChatNotice insère un encart d'information dans le fil, à la place du
// message qui n'a pas pu être envoyé.
//
// Le statut reste 200 : la cible du composer est le fil lui-même, et htmx
// n'insère rien sur une réponse d'erreur — un refus signalé par un code HTTP
// seul serait donc parfaitement invisible pour l'utilisateur, qui verrait sa
// saisie disparaître sans explication. Les refus d'autorisation, eux, gardent
// leur code : ils ne visent pas un utilisateur légitime.
func writeChatNotice(w http.ResponseWriter, r *http.Request, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	render(w, r, page.ChatNotice(message))
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event, data string) {
	fmt.Fprintf(w, "event: %s\n", event)
	for _, line := range strings.Split(data, "\n") {
		fmt.Fprintf(w, "data: %s\n", line)
	}
	fmt.Fprint(w, "\n")
	flusher.Flush()
}

// writeSSEComment écrit un commentaire SSE (ligne débutant par « : ») — trame
// de keep-alive ignorée par le client, qui maintient la connexion ouverte
// pendant les temps morts (appel d'outil long) pour qu'aucun proxy ne la coupe.
func writeSSEComment(w http.ResponseWriter, flusher http.Flusher, text string) {
	fmt.Fprintf(w, ": %s\n\n", text)
	flusher.Flush()
}

// writeAssistantFragment envoie la réponse de l'agent, dans son état actuel ou,
// si doneAt n'est pas nul, terminée à cette date.
func writeAssistantFragment(w http.ResponseWriter, flusher http.Flusher, r *http.Request, content, reasoning string, tools []string, doneAt time.Time) {
	var buf bytes.Buffer
	props := component.ChatMessageProps{Role: "assistant", Content: content, Reasoning: reasoning, Tools: tools, IsStreaming: doneAt.IsZero()}
	if !doneAt.IsZero() {
		props.Timestamp = formatTime(r.Context(), doneAt)
	}
	if err := component.ChatMessage(props).Render(r.Context(), &buf); err != nil {
		return
	}
	writeSSE(w, flusher, "message", buf.String())
}

// writeStreamStatus met à jour la zone de statut de la bulle (event « status »)
// avec un libellé d'activité ; un texte vide efface la zone. timed=true marque
// un statut chronométré côté client (appel d'outil en cours).
func writeStreamStatus(w http.ResponseWriter, flusher http.Flusher, r *http.Request, text string, timed bool) {
	var buf bytes.Buffer
	if err := page.AssistantStreamStatus(text, timed).Render(r.Context(), &buf); err != nil {
		return
	}
	writeSSE(w, flusher, "status", buf.String())
}

// writeStreamStopped remplace la zone de statut par la mention discrète d'une
// génération interrompue à la demande (event « status ») — elle survit à la
// fermeture du flux, contrairement au statut d'activité qui est effacé.
func writeStreamStopped(w http.ResponseWriter, flusher http.Flusher, r *http.Request, text string) {
	var buf bytes.Buffer
	if err := page.AssistantStreamStopped(text).Render(r.Context(), &buf); err != nil {
		return
	}
	writeSSE(w, flusher, "status", buf.String())
}

// writeStreamDiscarded vide la zone de bulle (event « message ») lorsqu'une
// génération est arrêtée avant d'avoir produit quoi que ce soit.
func writeStreamDiscarded(w http.ResponseWriter, flusher http.Flusher, r *http.Request) {
	var buf bytes.Buffer
	if err := page.AssistantStreamDiscarded().Render(r.Context(), &buf); err != nil {
		return
	}
	writeSSE(w, flusher, "message", buf.String())
}

// writeStreamError remplace la bulle assistant par un encart d'erreur
// actionnable (event « error » — même cible que « message ») portant un bouton
// « Réessayer ».
func writeStreamError(w http.ResponseWriter, flusher http.Flusher, r *http.Request, slug, sessionID, message string) {
	var buf bytes.Buffer
	if err := page.AssistantStreamError(slug, sessionID, message).Render(r.Context(), &buf); err != nil {
		return
	}
	writeSSE(w, flusher, "error", buf.String())
}

// friendlyStreamError traduit une erreur interne de génération en message
// actionnable, sans détail technique (l'erreur brute est logguée à part par
// l'appelant). PLAN §1.4. Quand le fournisseur a expliqué son refus, c'est son
// message qui est montré : lui seul dit quoi faire.
func friendlyStreamError(ctx context.Context, err error) string {
	var explained *port.ProviderError
	switch {
	case errors.As(err, &explained):
		return explained.Message
	case errors.Is(err, context.DeadlineExceeded):
		return i18n.T(ctx, "stream.error_timeout")
	case errors.Is(err, context.Canceled):
		return i18n.T(ctx, "stream.error_canceled")
	default:
		return i18n.T(ctx, "stream.error_unavailable")
	}
}

// statusLabel dérive le libellé de la zone de statut d'un changement d'étape.
func statusLabel(ctx context.Context, stage port.ChatStage) string {
	switch stage {
	case port.StageThinking:
		return i18n.T(ctx, "stream.status_thinking")
	case port.StageGenerating:
		return i18n.T(ctx, "stream.status_generating")
	default:
		return ""
	}
}

// StreamReply streame la réponse de l'agent via SSE (SPEC §Chat, point 6 ;
// PLAN-UX-CHAT §Phase 1). La boucle est rendue résiliente :
//   - timeout global de génération (h.StreamGenerationTimeout) — au delà, un
//     encart d'erreur remplace la bulle plutôt que de pendre ;
//   - keep-alive périodique (h.StreamHeartbeat) pendant les temps morts ;
//   - événements typés (message / status / error / done) consommés par
//     l'extension SSE htmx ;
//   - jamais de bulle laissée en état « streaming » (curseur figé) : sur
//     erreur/timeout on émet un encart d'erreur, sur succès la bulle finale
//     est ré-émise sans curseur.
//
// L'annulation du contexte (client déconnecté OU timeout) est propagée à
// StreamAssistantReply, qui arrête sa goroutine productrice — pas de fuite.
func (h *Handlers) StreamReply(w http.ResponseWriter, r *http.Request) {
	sessionIDStr := r.PathValue("sessionID")
	slug := r.PathValue("slug")
	user := currentUser(r)
	reqCtx := r.Context()

	sessionID, err := parseSessionID(sessionIDStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Propriété vérifiée avant toute chose : l'inscription au registre
	// ci-dessous supplante la génération en cours de la session, il ne faut donc
	// pas qu'un tiers puisse l'atteindre — StreamAssistantReply revérifie de
	// toute façon (SPEC §Sécurité).
	if _, err := h.ChatService.GetSession(reqCtx, sessionID, user.ID); err != nil {
		writeServiceError(w, r, err)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, i18n.T(reqCtx, "chat.streaming_unsupported"), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// Reprise après coupure : l'extension SSE se reconnecte d'elle-même quand
	// le flux tombe (proxy, réseau, onglet en veille) et rappelle cette route.
	// Sans garde, chaque reconnexion relance une génération complète — sur un
	// agent outillé, plusieurs minutes d'appels MCP et autant de tokens, pour
	// une réponse peut-être déjà en base. On laisse d'abord à la génération
	// interrompue le temps de finir de se persister, puis on rend la réponse
	// existante s'il y en a une. Un échec ne laissant aucune trace, une relance
	// légitime (bouton « Réessayer ») n'est jamais court-circuitée.
	if previous := h.generations.current(sessionID); previous != nil {
		waitCtx, waitCancel := context.WithTimeout(reqCtx, resumeGraceDelay)
		previous.wait(waitCtx)
		waitCancel()
	}
	if reply, err := h.ChatService.LastAssistantReply(reqCtx, sessionID, user.ID); err != nil {
		h.Logger.ErrorContext(reqCtx, "lecture de la dernière réponse avant ouverture du flux", "session_id", sessionID, "error", err)
	} else if reply != nil {
		h.Logger.InfoContext(reqCtx, "flux SSE rouvert sur une réponse déjà produite, génération non relancée", "session_id", sessionID)
		writeStreamStatus(w, flusher, r, "", false)
		writeAssistantFragment(w, flusher, r, reply.Content, reply.Reasoning, nil, reply.CreatedAt)
		writeSSE(w, flusher, "done", "ok")
		return
	}

	// Timeout global de génération : dérive du contexte de la requête, donc une
	// déconnexion client l'annule aussi. defer cancel() garantit que la
	// goroutine productrice de StreamAssistantReply est bien libérée.
	ctx, cancel := context.WithTimeout(reqCtx, h.StreamGenerationTimeout)
	defer cancel()

	// Inscription au registre : c'est ce qui rend la génération interruptible
	// depuis une autre requête (cf. StopReply). Elle précède l'appel au service,
	// qui peut être long avant le premier fragment (résumé de contexte, premier
	// appel d'outil) — l'arrêt doit rester possible pendant ce temps.
	stream := h.generations.begin(sessionID, cancel)
	defer h.generations.end(sessionID, stream)

	chunks, err := h.ChatService.StreamAssistantReply(ctx, sessionID, user)
	if err != nil {
		h.Logger.ErrorContext(ctx, "démarrage du streaming LLM", "error", err)
		writeStreamError(w, flusher, r, slug, sessionIDStr, friendlyStreamError(ctx, err))
		writeSSE(w, flusher, "done", "erreur")
		return
	}

	ticker := time.NewTicker(h.StreamHeartbeat)
	defer ticker.Stop()

	var content strings.Builder
	var reasoning strings.Builder
	var tools []string
	// Tours d'outils résolus pendant la génération, à persister avec la réponse
	// finale (cf. ChatService.FinalizeReply) : sans eux, l'agent perdrait au
	// tour suivant le résultat de ses propres recherches.
	var toolTurns []model.Message
	statusCleared := false
	var fatalErr error

loop:
	for {
		select {
		case <-ctx.Done():
			fatalErr = ctx.Err()
			break loop
		case <-ticker.C:
			writeSSEComment(w, flusher, "ping")
		case chunk, ok := <-chunks:
			if !ok {
				break loop
			}
			switch {
			case chunk.Err != nil:
				fatalErr = chunk.Err
				break loop
			case chunk.Stage != "":
				if !statusCleared {
					writeStreamStatus(w, flusher, r, statusLabel(ctx, chunk.Stage), false)
				}
			case chunk.Reasoning != "":
				// Raisonnement (« thinking ») : accumulé et ré-affiché dans la
				// section repliable au-dessus de la bulle, avant tout contenu.
				reasoning.WriteString(chunk.Reasoning)
				writeAssistantFragment(w, flusher, r, content.String(), reasoning.String(), tools, time.Time{})
			case chunk.Tool != nil:
				h.handleToolChunk(ctx, w, flusher, r, chunk.Tool, &content, &reasoning, &tools)
			case len(chunk.ToolTurn) > 0:
				toolTurns = append(toolTurns, chunk.ToolTurn...)
			default:
				content.WriteString(chunk.Content)
				// Premier contenu : on efface la zone de statut, la bulle prend
				// le relais visuel.
				if !statusCleared {
					writeStreamStatus(w, flusher, r, "", false)
					statusCleared = true
				}
				var doneAt time.Time
				if chunk.Done {
					doneAt = time.Now()
				}
				writeAssistantFragment(w, flusher, r, content.String(), reasoning.String(), tools, doneAt)
				if chunk.Done {
					break loop
				}
			}
		}
	}

	// Client parti (déconnexion) : ne rien écrire, la goroutine productrice est
	// libérée par defer cancel(). On distingue ce cas d'un timeout serveur, qui
	// lui laisse le client connecté et mérite un encart d'erreur.
	if reqCtx.Err() != nil {
		return
	}

	// Arrêt demandé par l'utilisateur : l'annulation n'est pas un échec. Ce qui
	// a déjà été produit est conservé — c'est tout l'intérêt du bouton, par
	// rapport à une simple fermeture du flux côté navigateur. Le contexte de
	// génération étant annulé, la persistance se fait sur un contexte détaché.
	if stream.stoppedByUser() {
		writeStreamStopped(w, flusher, r, i18n.T(ctx, "stream.stopped"))
		if content.Len() > 0 {
			persistCtx := context.WithoutCancel(reqCtx)
			if err := h.ChatService.FinalizeReply(persistCtx, sessionID, content.String(), reasoning.String(), toolTurns); err != nil {
				h.Logger.ErrorContext(persistCtx, "persistance de la réponse interrompue", "error", err)
			}
			writeAssistantFragment(w, flusher, r, content.String(), reasoning.String(), tools, time.Now())
		} else {
			// Rien n'a été produit : on retire la bulle en attente plutôt que de
			// laisser des points de frappe figés sous un flux clos.
			writeStreamDiscarded(w, flusher, r)
		}
		writeSSE(w, flusher, "done", "arrêté")
		return
	}

	// Dépassement du délai de génération : à l'expiration, deux cas du select
	// sont prêts en même temps — ctx.Done() et la fermeture du canal par
	// l'agent, qui réagit à la même annulation. Go en choisit un au hasard, et
	// la fermeture du canal gagne le plus souvent (l'agent est déjà en train de
	// rendre la main). Sans cette reprise, un timeout s'affiche alors comme
	// « aucune réponse produite », message qui envoie l'utilisateur réessayer
	// une génération qui échouera de la même façon.
	if fatalErr == nil && ctx.Err() != nil && reqCtx.Err() == nil {
		fatalErr = ctx.Err()
	}

	if fatalErr != nil {
		h.Logger.ErrorContext(ctx, "streaming LLM interrompu", "error", fatalErr)
		writeStreamStatus(w, flusher, r, "", false)
		writeStreamError(w, flusher, r, slug, sessionIDStr, friendlyStreamError(ctx, fatalErr))
		writeSSE(w, flusher, "done", "erreur")
		return
	}

	writeStreamStatus(w, flusher, r, "", false)
	if content.Len() == 0 {
		// Fin propre mais aucune réponse produite : on n'a rien à persister,
		// mieux vaut proposer un retry qu'une bulle vide. Ce chemin était
		// jusqu'ici parfaitement silencieux côté serveur — l'encart apparaissait
		// en production sans la moindre ligne de log pour l'expliquer.
		h.Logger.WarnContext(ctx, "génération terminée sans contenu",
			"session_id", sessionID, "tool_turns", len(toolTurns), "tools", len(tools), "reasoning_len", reasoning.Len())
		writeStreamError(w, flusher, r, slug, sessionIDStr, i18n.T(ctx, "stream.error_empty"))
		writeSSE(w, flusher, "done", "erreur")
		return
	}

	if err := h.ChatService.FinalizeReply(ctx, sessionID, content.String(), reasoning.String(), toolTurns); err != nil {
		h.Logger.ErrorContext(ctx, "persistance de la réponse de l'agent", "error", err)
	}
	// Ré-émission de la bulle finale sans curseur (section de raisonnement
	// repliée) : garantit qu'aucun fragment « streaming » ne reste affiché si le
	// flux s'est clos sans fragment Done.
	writeAssistantFragment(w, flusher, r, content.String(), reasoning.String(), tools, time.Now())
	writeSSE(w, flusher, "done", "ok")
}

// handleToolChunk traduit un événement de cycle de vie d'outil en retour
// visuel : pastille d'outil au-dessus de la bulle (début) et libellé de statut.
func (h *Handlers) handleToolChunk(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, r *http.Request, tool *port.ToolActivity, content, reasoning *strings.Builder, tools *[]string) {
	switch tool.Phase {
	case port.ToolPhaseStart:
		*tools = append(*tools, tool.Name)
		writeAssistantFragment(w, flusher, r, content.String(), reasoning.String(), *tools, time.Time{})
		writeStreamStatus(w, flusher, r, i18n.T(ctx, "stream.status_tool", "Tool", tool.Name), true)
	case port.ToolPhaseEnd:
		if tool.Err != nil {
			writeStreamStatus(w, flusher, r, i18n.T(ctx, "stream.status_tool_failed", "Tool", tool.Name), false)
		} else {
			writeStreamStatus(w, flusher, r, i18n.T(ctx, "stream.status_analyzing"), false)
		}
	}
}

// RetryReply relance la génération de la réponse de l'agent après un échec :
// comme aucune réponse assistant n'est persistée en cas d'erreur (cf.
// StreamReply), il suffit de renvoyer un nouveau placeholder qui rouvre le
// flux SSE depuis l'historique inchangé (PLAN §1.4).
func (h *Handlers) RetryReply(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	sessionID, err := parseSessionID(sessionIDStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Vérifie la propriété de session avant de rouvrir un flux (SPEC §Sécurité).
	if _, err := h.ChatService.GetSession(ctx, sessionID, user.ID); err != nil {
		writeServiceError(w, r, err)
		return
	}

	render(w, r, page.AssistantStreamPlaceholder(slug, sessionIDStr))
}

// StopReply interrompt la génération en cours pour la session. L'arrêt est
// asynchrone : on annule le contexte du flux, c'est StreamReply qui conserve ce
// qui a déjà été produit, ferme proprement le flux SSE et débloque ainsi le
// composer côté client. Cette requête n'a donc rien à rendre.
//
// Ne rien trouver à arrêter n'est pas une erreur : la génération vient
// simplement de se terminer d'elle-même entre le clic et l'arrivée de la
// requête.
func (h *Handlers) StopReply(w http.ResponseWriter, r *http.Request) {
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	sessionID, err := parseSessionID(sessionIDStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Le registre est indexé par session seule : sans ce contrôle, n'importe
	// quel utilisateur authentifié pourrait couper la génération d'un autre.
	if _, err := h.ChatService.GetSession(ctx, sessionID, user.ID); err != nil {
		writeServiceError(w, r, err)
		return
	}

	h.generations.stop(sessionID)
	w.WriteHeader(http.StatusNoContent)
}

// messageHref est l'URL de base d'un message dans une session — support des
// actions d'édition (cf. component.ChatMessageProps.Href).
func messageHref(slug, sessionID string, messageID model.MessageID) string {
	return fmt.Sprintf("/projects/%s/chat/%s/messages/%d", slug, sessionID, messageID)
}

// parseMessageID lit l'identifiant de message d'un segment d'URL.
func parseMessageID(s string) (model.MessageID, error) {
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, err
	}
	return model.MessageID(v), nil
}

// EditMessageForm remplace la bulle d'un message utilisateur par sa zone
// d'édition (fragment htmx ciblant la bulle elle-même).
func (h *Handlers) EditMessageForm(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	sessionID, messageID, ok := h.messageParams(w, r)
	if !ok {
		return
	}

	msg, err := h.ChatService.UserMessage(ctx, sessionID, user.ID, messageID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	render(w, r, component.ChatMessageEditor(component.ChatMessageEditorProps{
		Href:    messageHref(slug, sessionIDStr, msg.ID),
		Content: msg.Content,
	}))
}

// MessageView réaffiche un message utilisateur tel qu'il est persisté — sert
// l'annulation d'une édition, qui restaure la bulle d'origine.
func (h *Handlers) MessageView(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	sessionID, messageID, ok := h.messageParams(w, r)
	if !ok {
		return
	}

	msg, err := h.ChatService.UserMessage(ctx, sessionID, user.ID, messageID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	render(w, r, component.ChatMessage(component.ChatMessageProps{
		Role:        string(msg.Role),
		Content:     msg.Content,
		Timestamp:   formatTime(ctx, msg.CreatedAt),
		Href:        messageHref(slug, sessionIDStr, msg.ID),
		Attachments: attachmentChips(msg.Attachments),
	}))
}

// EditMessage réécrit un message utilisateur et relance la conversation depuis
// ce point : tout ce qui suivait est supprimé (cf.
// ChatService.EditUserMessage), et le fragment retourné remplace l'intégralité
// du fil par l'historique rembobiné suivi du placeholder qui rouvre aussitôt un
// flux de génération.
func (h *Handlers) EditMessage(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	sessionID, messageID, ok := h.messageParams(w, r)
	if !ok {
		return
	}

	content := strings.TrimSpace(r.FormValue("content"))
	if content == "" {
		http.Error(w, i18n.T(ctx, "chat.empty_message"), http.StatusBadRequest)
		return
	}

	// Une génération peut encore tourner sur l'historique d'avant. On la coupe
	// ET on attend qu'elle ait fini : l'arrêt étant asynchrone, rembobiner sans
	// attendre laisserait sa réponse s'écrire après coup, orpheline sous le
	// message corrigé.
	if stream := h.generations.stop(sessionID); stream != nil {
		stream.wait(ctx)
	}

	if _, err := h.ChatService.EditUserMessage(ctx, sessionID, user.ID, messageID, content); err != nil {
		if errors.Is(err, service.ErrSessionHasTicket) {
			http.Error(w, i18n.T(ctx, "chat.session_has_ticket"), http.StatusConflict)
			return
		}
		writeServiceError(w, r, err)
		return
	}

	refreshSessionList(w)

	messages, err := h.ChatService.ListMessages(ctx, sessionID, user.ID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	render(w, r, page.ConversationFragment(slug, sessionIDStr,
		buildMessageProps(ctx, messages, slug, sessionIDStr, true)))
	// La correction est faite : un titre illisible ne doit pas en priver la page.
	title, excerpt, err := h.ChatService.SessionTitle(ctx, sessionID, user.ID)
	if err != nil {
		h.Logger.ErrorContext(ctx, "lecture du titre après correction", "session_id", sessionID, "error", err)
	} else if title == "" {
		render(w, r, page.SessionUntitled(slug, sessionIDStr, excerpt))
	}
}

// refreshSessionList fait relire la liste du rail par la page : la conversation
// vient d'y changer de date et de rang. La fin d'une réponse, qui change aussi
// la date, a le même effet (htmx:sseClose). C'est le champ de recherche qui s'en
// charge (cf. page.sessionSearch), pour que la recherche en cours soit gardée.
func refreshSessionList(w http.ResponseWriter) {
	w.Header().Set("HX-Trigger", "edc:activity")
}

// messageParams extrait le couple (session, message) de l'URL, en répondant
// 404 sur un segment illisible.
func (h *Handlers) messageParams(w http.ResponseWriter, r *http.Request) (model.SessionID, model.MessageID, bool) {
	sessionID, err := parseSessionID(r.PathValue("sessionID"))
	if err != nil {
		http.NotFound(w, r)
		return 0, 0, false
	}
	messageID, err := parseMessageID(r.PathValue("messageID"))
	if err != nil {
		http.NotFound(w, r)
		return 0, 0, false
	}
	return sessionID, messageID, true
}

// HandoverModalHandler ouvre la fenêtre « Transformer en ticket » : affiche
// immédiatement l'état "Analyse de la session…" de la maquette, qui se
// déclenche lui-même vers HandoverDraftHandler une fois inséré dans le DOM
// (hx-trigger="load" — cf. page.HandoverModal).
func (h *Handlers) HandoverModalHandler(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	// Le handover produit un ticket : indisponible pour un projet chat-only.
	if !h.ticketsEnabled(slug) {
		http.NotFound(w, r)
		return
	}

	sessionID, err := parseSessionID(sessionIDStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Vérifie la propriété avant d'ouvrir la fenêtre — une session qui
	// n'appartient pas à l'utilisateur ne doit jamais être exposée, même
	// dans cet état transitoire (SPEC §Sécurité).
	if _, err := h.ChatService.GetSession(ctx, sessionID, user.ID); err != nil {
		writeServiceError(w, r, err)
		return
	}

	render(w, r, page.HandoverModal(slug, sessionIDStr))
}

// HandoverDraftHandler génère le brouillon de ticket via le LLM et remplace
// l'état de chargement de la modale par le formulaire éditable
// (SPEC §Handover, point 14).
func (h *Handlers) HandoverDraftHandler(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	// Le handover produit un ticket : indisponible pour un projet chat-only.
	if !h.ticketsEnabled(slug) {
		http.NotFound(w, r)
		return
	}

	sessionID, err := parseSessionID(sessionIDStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	title, body, templateName, err := h.HandoverService.GenerateDraft(ctx, sessionID, user)
	errMsg := ""
	if err != nil {
		if errors.Is(err, service.ErrForbidden) {
			http.Error(w, i18n.T(ctx, "common.forbidden"), http.StatusForbidden)
			return
		}
		if errors.Is(err, service.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		// Échec de génération du brouillon : brouillon vide éditable + message
		// non bloquant (SPEC §Edge Cases).
		h.Logger.ErrorContext(ctx, "génération du brouillon de ticket", "error", err)
		errMsg = i18n.T(ctx, "handover.draft_failed")
	}

	render(w, r, page.HandoverDraftFragment(slug, sessionIDStr, title, body, templateName, errMsg))
}

// HandoverSubmit crée le ticket à partir du brouillon validé/édité. Requête
// htmx : succès signalé via l'en-tête HX-Redirect (navigation complète vers
// le ticket créé), erreur réaffichée dans la modale (SPEC §Handover,
// points 16-19).
func (h *Handlers) HandoverSubmit(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	sessionIDStr := r.PathValue("sessionID")
	user := currentUser(r)
	ctx := r.Context()

	// Le handover produit un ticket : indisponible pour un projet chat-only.
	if !h.ticketsEnabled(slug) {
		http.NotFound(w, r)
		return
	}

	sessionID, err := parseSessionID(sessionIDStr)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	body := strings.TrimSpace(r.FormValue("body"))
	// Modèle retenu lors de la génération du brouillon, reconduit tel quel par
	// le formulaire (champ caché) — un nom hors des candidats du demandeur est
	// simplement ignoré à la création (cf. TicketService.CreateDirect).
	templateName := strings.TrimSpace(r.FormValue("template"))
	if title == "" || body == "" {
		render(w, r, page.HandoverDraftFragment(slug, sessionIDStr, title, body, templateName, "Le titre et le corps sont requis."))
		return
	}

	ticket, err := h.HandoverService.Submit(ctx, sessionID, user, title, body, templateName)
	if err != nil {
		if errors.Is(err, service.ErrForbidden) {
			http.Error(w, i18n.T(ctx, "common.forbidden"), http.StatusForbidden)
			return
		}
		if errors.Is(err, service.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		h.Logger.ErrorContext(ctx, "création du ticket (handover)", "error", err)
		render(w, r, page.HandoverDraftFragment(slug, sessionIDStr, title, body, templateName, i18n.T(ctx, "handover.create_failed")))
		return
	}

	h.attachSessionFiles(r, slug, sessionID, ticket.Ref, user)

	w.Header().Set("HX-Redirect", fmt.Sprintf("/projects/%s/tickets/%s", slug, ticket.Ref))
}

// attachSessionFiles rattache au ticket issu du handover les fichiers joints à
// la conversation, puis en insère les liens dans le corps — même déroulé que la
// création directe (cf. CreateTicket) : le backend n'accepte une pièce jointe
// qu'une fois le ticket créé.
//
// Aucun échec n'est fatal : le ticket existe et porte déjà le récit de la
// conversation. Une pièce jointe manquante est journalisée et le demandeur peut
// la redéposer en commentaire, alors qu'échouer ici lui ferait perdre le ticket
// qu'il vient de valider.
//
// Le rôle passé est celui d'un demandeur ordinaire : l'autorisation porte sur le
// ticket, dont il est le déclarant (cf. TicketService.authorize).
func (h *Handlers) attachSessionFiles(r *http.Request, slug string, sessionID model.SessionID, ref model.TicketRef, user *model.User) {
	ctx := r.Context()
	if h.AttachmentService == nil {
		return
	}

	project, ok := h.Registry.ProjectByID[model.ProjectID(slug)]
	if !ok {
		return
	}

	files, err := h.AttachmentService.ListBySession(ctx, sessionID, user.ID)
	if err != nil {
		h.Logger.ErrorContext(ctx, "lecture des pièces jointes de la session", "session_id", sessionID, "error", err)
		return
	}

	links := make([]string, 0, len(files))
	for _, f := range files {
		content, _, err := h.AttachmentService.Open(ctx, f.Ref, user)
		if err != nil {
			h.Logger.ErrorContext(ctx, "ouverture d'une pièce jointe pour le ticket", "ref", f.Ref, "error", err)
			continue
		}
		attachment, err := h.TicketService.UploadAttachment(ctx, project.ID, user, model.RoleUser, ref, f.Filename, content)
		content.Close()
		if err != nil {
			h.Logger.ErrorContext(ctx, "téléversement d'une pièce jointe de conversation", "ticket_ref", ref, "error", err)
			continue
		}
		links = append(links, i18n.T(ctx, "tickets.attachment_link",
			"Name", attachment.Name,
			"Href", fmt.Sprintf("/projects/%s/tickets/%s/attachments/%s", slug, ref, attachment.ID),
			"Size", formatFileSize(attachment.Size)))
	}

	if len(links) == 0 {
		return
	}
	if err := h.TicketService.AppendAttachmentLinks(ctx, project.ID, user, model.RoleUser, ref, links); err != nil {
		h.Logger.ErrorContext(ctx, "insertion des liens de pièces jointes de conversation", "ticket_ref", ref, "error", err)
	}
}
