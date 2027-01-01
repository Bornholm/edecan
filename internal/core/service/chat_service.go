package service

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

// Seuils de déclenchement du résumé automatique de contexte (SPEC §Chat,
// point 11). Choix arbitraire pour le MVP — à ajuster selon le modèle/
// fournisseur retenu (cf. SPEC §Open Questions, point 3).
const (
	summarizeMinMessages = 20
	summarizeKeepRecent  = 8
)

// ChatService porte les cas d'usage de la conversation (SPEC §Chat).
type ChatService struct {
	sessions   port.SessionRepository
	messages   port.MessageRepository
	projects   map[model.ProjectID]model.Project
	agents     map[model.AgentID]model.Agent
	chatAgents map[model.AgentID]port.ChatAgent
	personas   model.Personas
	// matchEmail teste la correspondance d'un email à un pattern. Injecté par
	// l'appelant (cf. auth.MatchesPattern) pour garder la primitive de
	// correspondance hors du domaine, à l'image de Project.RoleFor.
	matchEmail func(email, pattern string) bool
	// media, s'il est non nil, permet de purger les médias d'une session
	// supprimée (cf. DeleteSession).
	media port.ChatMediaRepository
	// attachments et attachmentStore, s'ils sont non nil, activent les fichiers
	// joints aux messages : le premier porte leurs métadonnées, le second leur
	// contenu. Laissés nil (aucun magasin configuré), l'envoi de fichiers est
	// refusé et rien n'est proposé côté interface (cf. AttachmentsEnabled).
	attachments     port.MessageAttachmentRepository
	attachmentStore port.AttachmentStore
	// titling porte, par session, la rédaction de titre en cours (cf.
	// EnsureTitle) : un canal fermé à la fin. L'état est propre au processus ; à
	// plusieurs, un titre serait rédigé deux fois, mais seul le premier est écrit.
	titling sync.Map
	// titleMu empêche qu'un titre périmé soit enregistré juste après avoir été
	// retiré (cf. saveAutoTitle et dropStaleTitle).
	titleMu sync.Mutex
}

// Bornes du contenu de pièce jointe transmis au modèle. Au-delà, seule
// l'existence du fichier lui est signalée — il reste joint au ticket lors d'un
// handover, où un humain pourra l'ouvrir.
//
// Les deux valeurs diffèrent parce que le coût diffère : une image est encodée
// en base64 (environ un tiers de volume en plus) et consommée d'un bloc, alors
// qu'un fichier texte entre directement dans le prompt, où quelques centaines
// de kilo-octets suffisent déjà à saturer la fenêtre de contexte de la plupart
// des modèles.
const (
	maxImageContextBytes = 4 << 20   // 4 Mio
	maxTextContextBytes  = 256 << 10 // 256 Kio
)

// NewAttachment décrit un fichier soumis avec un message. Content est lu une
// seule fois, au moment du stockage ; l'appelant reste responsable de sa
// fermeture éventuelle.
type NewAttachment struct {
	Filename string
	MimeType string
	Content  io.Reader
}

// ChatServiceOption configure une dépendance optionnelle du service.
type ChatServiceOption func(*ChatService)

// WithChatMedia branche le dépôt des médias produits par les outils, pour que
// la suppression d'une session emporte les siens.
func WithChatMedia(media port.ChatMediaRepository) ChatServiceOption {
	return func(s *ChatService) {
		s.media = media
	}
}

// WithAttachments active les fichiers joints aux messages : repo porte leurs
// métadonnées, store leur contenu. Les deux vont de pair — sans magasin, une
// pièce jointe n'aurait pas d'octets à référencer.
func WithAttachments(repo port.MessageAttachmentRepository, store port.AttachmentStore) ChatServiceOption {
	return func(s *ChatService) {
		if repo == nil || store == nil {
			return
		}
		s.attachments = repo
		s.attachmentStore = store
	}
}

func NewChatService(
	sessions port.SessionRepository,
	messages port.MessageRepository,
	projects map[model.ProjectID]model.Project,
	agents map[model.AgentID]model.Agent,
	chatAgents map[model.AgentID]port.ChatAgent,
	personas model.Personas,
	matchEmail func(email, pattern string) bool,
	funcs ...ChatServiceOption,
) *ChatService {
	s := &ChatService{
		sessions:   sessions,
		messages:   messages,
		projects:   projects,
		agents:     agents,
		chatAgents: chatAgents,
		personas:   personas,
		matchEmail: matchEmail,
	}
	for _, fn := range funcs {
		fn(s)
	}
	return s
}

func (s *ChatService) projectAgent(projectID model.ProjectID) (model.Project, model.Agent, port.ChatAgent, error) {
	project, ok := s.projects[projectID]
	if !ok {
		return model.Project{}, model.Agent{}, nil, ErrNotFound
	}
	agent, ok := s.agents[project.AgentID]
	if !ok {
		return model.Project{}, model.Agent{}, nil, fmt.Errorf("agent %q introuvable pour le projet %q", project.AgentID, project.ID)
	}
	chatAgent, ok := s.chatAgents[project.AgentID]
	if !ok {
		return model.Project{}, model.Agent{}, nil, fmt.Errorf("agent LLM %q introuvable pour le projet %q", project.AgentID, project.ID)
	}
	return project, agent, chatAgent, nil
}

// StartSession démarre une nouvelle session de chat sur un projet
// (SPEC §Chat, points 5 et 8 : plusieurs sessions parallèles par User/projet).
func (s *ChatService) StartSession(ctx context.Context, projectID model.ProjectID, userID model.UserID, title string) (*model.Session, error) {
	if _, ok := s.projects[projectID]; !ok {
		return nil, ErrNotFound
	}
	now := time.Now()
	sess := &model.Session{
		ProjectID: projectID,
		UserID:    userID,
		Title:     title,
		Status:    model.SessionStatusActive,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.sessions.Save(ctx, sess); err != nil {
		return nil, err
	}
	return sess, nil
}

// ListSessions retourne les sessions de userID sur projectID, triées par
// dernière activité (SPEC §Chat, point 9 : reprise de session).
func (s *ChatService) ListSessions(ctx context.Context, projectID model.ProjectID, userID model.UserID) ([]*model.Session, error) {
	return s.sessions.ListByUserAndProject(ctx, userID, projectID)
}

// GetSession retourne la session sessionID si elle appartient à userID.
func (s *ChatService) GetSession(ctx context.Context, sessionID model.SessionID, userID model.UserID) (*model.Session, error) {
	return getOwnedSession(ctx, s.sessions, sessionID, userID)
}

// DeleteSession supprime définitivement une session et son historique
// (messages, fichiers joints, médias), après vérification de propriété. Une
// session déjà convertie en ticket ne peut pas être supprimée : elle fait
// partie du fil d'audit du ticket (ErrSessionHasTicket) — c'est à l'appelant
// de ne pas proposer l'action dans ce cas (cf. SessionEntry.TicketRef côté
// UI), cette vérification serveur reste l'autorité (SPEC §Sécurité).
func (s *ChatService) DeleteSession(ctx context.Context, sessionID model.SessionID, userID model.UserID) error {
	sess, err := getOwnedSession(ctx, s.sessions, sessionID, userID)
	if err != nil {
		return err
	}
	if sess.HasBeenConvertedToTicket() {
		return ErrSessionHasTicket
	}

	// Les pièces jointes partent avec les messages qui les portaient. Comme pour
	// les médias d'outils, seul leur enregistrement disparaît : les octets
	// restent dans le magasin, qui n'expose pas de suppression, mais plus
	// aucune URL ne les atteint.
	if s.attachments != nil {
		if err := s.attachments.DeleteBySession(ctx, sessionID); err != nil {
			return err
		}
	}
	if err := s.messages.DeleteBySession(ctx, sessionID); err != nil {
		return err
	}
	// Coupe l'accès aux médias produits par les outils de cette session : sans
	// leur enregistrement, leur URL ne résout plus rien. Les octets, eux,
	// restent dans le magasin de pièces jointes, qui n'expose pas de
	// suppression (cf. port.AttachmentStore) — ils ne sont plus atteignables.
	if s.media != nil {
		if err := s.media.DeleteBySession(ctx, sessionID); err != nil {
			return err
		}
	}
	if err := s.sessions.Delete(ctx, sessionID); err != nil {
		return err
	}

	// Libère toute ressource par session de l'agent (ex. connexion MCP,
	// cf. port.ChatAgent.ForgetSession) — best-effort : la session est de
	// toute façon déjà supprimée à ce stade.
	if _, _, chatAgent, err := s.projectAgent(sess.ProjectID); err == nil {
		chatAgent.ForgetSession(fmt.Sprintf("%d", sessionID))
	}

	return nil
}

// ListMessages retourne les messages de la session, après vérification de
// propriété.
func (s *ChatService) ListMessages(ctx context.Context, sessionID model.SessionID, userID model.UserID) ([]*model.Message, error) {
	if _, err := getOwnedSession(ctx, s.sessions, sessionID, userID); err != nil {
		return nil, err
	}
	messages, err := s.messages.ListBySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.hydrateAttachments(ctx, messages); err != nil {
		return nil, err
	}
	return messages, nil
}

// AttachmentsEnabled indique que les fichiers joints sont disponibles — faux
// tant qu'aucun magasin n'est configuré. L'interface s'y conforme (pas de
// bouton de sélection), et PostUserMessage refuse de toute façon les fichiers
// dans ce cas : c'est cette méthode qui reste l'autorité.
func (s *ChatService) AttachmentsEnabled() bool {
	return s.attachments != nil && s.attachmentStore != nil
}

// PostUserMessage persiste un message User, ses éventuelles pièces jointes, et
// touche la session (SPEC §Chat, point 7).
//
// Les fichiers sont stockés après le message : ils portent son identifiant, qui
// n'existe qu'une fois celui-ci enregistré. Un fichier qui échoue à être stocké
// ne fait pas échouer l'envoi — perdre une pièce jointe est moins grave que
// perdre la question posée —, mais l'erreur est journalisée et le message
// retourné ne le référence pas.
func (s *ChatService) PostUserMessage(ctx context.Context, sessionID model.SessionID, userID model.UserID, content string, files ...NewAttachment) (*model.Message, error) {
	sess, err := getOwnedSession(ctx, s.sessions, sessionID, userID)
	if err != nil {
		return nil, err
	}
	if len(files) > 0 && !s.AttachmentsEnabled() {
		return nil, ErrAttachmentsUnavailable
	}

	msg := &model.Message{SessionID: sessionID, Role: model.MessageRoleUser, Content: content, CreatedAt: time.Now()}
	if err := s.messages.Save(ctx, msg); err != nil {
		return nil, err
	}

	msg.Attachments = s.storeAttachments(ctx, msg, files)

	sess.UpdatedAt = time.Now()
	if err := s.sessions.Save(ctx, sess); err != nil {
		return nil, err
	}
	return msg, nil
}

// storeAttachments persiste le contenu puis les métadonnées de chaque fichier
// joint à msg, et retourne ceux qui ont abouti.
func (s *ChatService) storeAttachments(ctx context.Context, msg *model.Message, files []NewAttachment) []model.MessageAttachment {
	stored := make([]model.MessageAttachment, 0, len(files))
	for _, f := range files {
		ref, filename, size, err := s.attachmentStore.Save(ctx, f.Filename, f.Content)
		if err != nil {
			slog.ErrorContext(ctx, "stockage d'une pièce jointe", "session_id", msg.SessionID, "filename", f.Filename, "error", err)
			continue
		}

		a := model.MessageAttachment{
			MessageID: msg.ID,
			SessionID: msg.SessionID,
			Ref:       model.AttachmentRef(ref),
			Filename:  filename,
			MimeType:  f.MimeType,
			Size:      size,
			CreatedAt: time.Now(),
		}
		if err := s.attachments.Save(ctx, &a); err != nil {
			// Les octets sont écrits mais rien ne les référence : ils deviennent
			// inatteignables, comme lors de la suppression d'une session (le
			// magasin n'expose pas de suppression, cf. port.AttachmentStore).
			slog.ErrorContext(ctx, "enregistrement d'une pièce jointe", "session_id", msg.SessionID, "filename", filename, "error", err)
			continue
		}
		stored = append(stored, a)
	}
	return stored
}

// hydrateAttachments rattache à chaque message ses pièces jointes, en une seule
// requête pour tout le fil. Sans magasin configuré, ne fait rien : les messages
// gardent leur liste vide.
func (s *ChatService) hydrateAttachments(ctx context.Context, messages []*model.Message) error {
	if !s.AttachmentsEnabled() || len(messages) == 0 {
		return nil
	}

	ids := make([]model.MessageID, 0, len(messages))
	for _, m := range messages {
		ids = append(ids, m.ID)
	}
	found, err := s.attachments.ListByMessages(ctx, ids)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return nil
	}

	byMessage := make(map[model.MessageID][]model.MessageAttachment, len(found))
	for _, a := range found {
		byMessage[a.MessageID] = append(byMessage[a.MessageID], *a)
	}
	for _, m := range messages {
		m.Attachments = byMessage[m.ID]
	}
	return nil
}

// UserMessage retourne le message messageID s'il appartient à une session de
// userID et qu'il émane bien de l'utilisateur — seul un message d'utilisateur
// est rééditable. Tout autre cas est indiscernable d'une ressource absente
// (ErrNotFound) : un identifiant de message d'une autre session ne doit rien
// révéler (SPEC §Sécurité).
func (s *ChatService) UserMessage(ctx context.Context, sessionID model.SessionID, userID model.UserID, messageID model.MessageID) (*model.Message, error) {
	if _, err := getOwnedSession(ctx, s.sessions, sessionID, userID); err != nil {
		return nil, err
	}
	msg, err := s.messages.FindByID(ctx, messageID)
	if err != nil {
		return nil, err
	}
	if msg == nil || msg.SessionID != sessionID || msg.Role != model.MessageRoleUser {
		return nil, ErrNotFound
	}
	if err := s.hydrateAttachments(ctx, []*model.Message{msg}); err != nil {
		return nil, err
	}
	return msg, nil
}

// EditUserMessage réécrit un message de l'utilisateur et rembobine la
// conversation à ce point : tout ce qui le suivait (réponses de l'agent, tours
// d'outils, résumés, messages ultérieurs) est supprimé, de sorte que la
// génération relancée reparte d'un historique cohérent avec le message corrigé.
//
// Une session déjà convertie en ticket est refusée (ErrSessionHasTicket) : sa
// conversation fait partie du fil d'audit du ticket, la réécrire la
// désolidariserait de ce qui a été rapporté — même raison que
// DeleteSession.
func (s *ChatService) EditUserMessage(ctx context.Context, sessionID model.SessionID, userID model.UserID, messageID model.MessageID, content string) (*model.Message, error) {
	sess, err := getOwnedSession(ctx, s.sessions, sessionID, userID)
	if err != nil {
		return nil, err
	}
	if sess.HasBeenConvertedToTicket() {
		return nil, ErrSessionHasTicket
	}

	msg, err := s.UserMessage(ctx, sessionID, userID, messageID)
	if err != nil {
		return nil, err
	}

	// Ordre voulu : la troncature d'abord, la réécriture ensuite. L'inverse
	// laisserait, en cas d'échec de la suppression, un message modifié suivi des
	// réponses à sa version précédente.
	if err := s.deleteAttachmentsAfter(ctx, sessionID, msg); err != nil {
		return nil, err
	}
	if err := s.messages.DeleteAfter(ctx, sessionID, msg); err != nil {
		return nil, err
	}

	msg.Content = content
	if err := s.messages.Save(ctx, msg); err != nil {
		return nil, err
	}
	if err := s.dropStaleTitle(ctx, sessionID, userID); err != nil {
		return nil, err
	}

	sess.UpdatedAt = time.Now()
	if err := s.sessions.Save(ctx, sess); err != nil {
		return nil, err
	}
	return msg, nil
}

// deleteAttachmentsAfter supprime les pièces jointes des messages postérieurs à
// from — pendant du rembobinage opéré sur les messages eux-mêmes.
//
// Les messages à purger sont déterminés en Go, sur la liste déjà triée par le
// repository, plutôt qu'en réimplémentant en SQL le critère d'ordre de
// MessageRepository.DeleteAfter : deux expressions du même ordre finiraient par
// diverger, et une pièce jointe orpheline resterait accessible par son URL alors
// que son message n'existe plus.
func (s *ChatService) deleteAttachmentsAfter(ctx context.Context, sessionID model.SessionID, from *model.Message) error {
	if !s.AttachmentsEnabled() {
		return nil
	}

	all, err := s.messages.ListBySession(ctx, sessionID)
	if err != nil {
		return err
	}
	obsolete := make([]model.MessageID, 0, len(all))
	seen := false
	for _, m := range all {
		if seen {
			obsolete = append(obsolete, m.ID)
			continue
		}
		if m.ID == from.ID {
			seen = true
		}
	}
	return s.attachments.DeleteByMessages(ctx, obsolete)
}

// llmContext retourne le contexte à transmettre au LLM : si un résumé a déjà
// été généré, seuls le résumé et les messages postérieurs sont inclus — le
// reste de l'historique demeure persisté et consultable, seul le prompt
// envoyé au LLM est réduit (SPEC §Chat, point 11).
func (s *ChatService) llmContext(ctx context.Context, sessionID model.SessionID) ([]model.Message, error) {
	all, err := s.messages.ListBySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	lastSummary := -1
	for i, m := range all {
		if m.Role == model.MessageRoleSummary {
			lastSummary = i
		}
	}

	start := 0
	if lastSummary >= 0 {
		start = lastSummary
	}
	kept := all[start:]

	// Les pièces jointes ne sont hydratées que sur cette fenêtre : le résumé a
	// déjà écarté les échanges antérieurs, il serait absurde d'en recharger le
	// contenu. C'est aussi ce qui borne, en pratique, le volume rechargé à
	// chaque tour.
	if err := s.hydrateAttachments(ctx, kept); err != nil {
		return nil, err
	}
	s.loadAttachmentData(ctx, kept)

	history := make([]model.Message, 0, len(kept))
	for _, m := range kept {
		history = append(history, *m)
	}
	return history, nil
}

// loadAttachmentData charge le contenu des pièces jointes que le modèle peut
// exploiter — images et fichiers texte, dans la limite des bornes de contexte.
// Un fichier laissé sans contenu (trop volumineux, format opaque, lecture en
// échec) n'est pas perdu pour autant : l'agent en reçoit la mention et le
// fichier suit la session jusqu'au ticket.
//
// Un échec de lecture est journalisé sans interrompre la génération : mieux
// vaut une réponse fondée sur le seul texte qu'aucune réponse.
func (s *ChatService) loadAttachmentData(ctx context.Context, messages []*model.Message) {
	if !s.AttachmentsEnabled() {
		return
	}
	for _, m := range messages {
		for i := range m.Attachments {
			a := &m.Attachments[i]
			if !contextEligible(*a) {
				continue
			}
			data, err := s.readAttachment(ctx, *a)
			if err != nil {
				slog.ErrorContext(ctx, "lecture d'une pièce jointe pour le contexte du modèle",
					"session_id", m.SessionID, "ref", a.Ref, "error", err)
				continue
			}
			a.Data = data
		}
	}
}

// contextEligible décide si le contenu d'une pièce jointe a vocation à entrer
// dans le contexte du modèle, selon sa nature et sa taille.
func contextEligible(a model.MessageAttachment) bool {
	switch a.Kind() {
	case model.AttachmentKindImage:
		return a.Size > 0 && a.Size <= maxImageContextBytes
	case model.AttachmentKindText:
		return a.Size > 0 && a.Size <= maxTextContextBytes
	default:
		return false
	}
}

func (s *ChatService) readAttachment(ctx context.Context, a model.MessageAttachment) ([]byte, error) {
	content, _, err := s.attachmentStore.Open(ctx, string(a.Ref))
	if err != nil {
		return nil, err
	}
	defer content.Close()
	// La lecture est bornée par la taille annoncée : un magasin qui retournerait
	// davantage que ce qui a été enregistré ne doit pas pouvoir gonfler le
	// prompt sans limite.
	return io.ReadAll(io.LimitReader(content, a.Size))
}

// StreamAssistantReply génère, en la streamant, la réponse de l'agent pour la
// session — résumant si besoin le contexte avant de poursuivre (SPEC §Chat,
// points 6, 10, 11). L'appelant DOIT consommer le channel jusqu'à fermeture
// ou annulation de ctx (cf. PLAN.md §Phase 4) puis appeler FinalizeReply.
func (s *ChatService) StreamAssistantReply(ctx context.Context, sessionID model.SessionID, user *model.User) (<-chan port.ChatChunk, error) {
	sess, err := getOwnedSession(ctx, s.sessions, sessionID, user.ID)
	if err != nil {
		return nil, err
	}

	_, agent, chatAgent, err := s.projectAgent(sess.ProjectID)
	if err != nil {
		return nil, err
	}

	// Applique les personas correspondant à l'utilisateur pour ce projet :
	// leur contexte enrichit le prompt système et leurs serveurs MCP s'ajoutent
	// à ceux de l'agent (agent est une copie — sûr à muter ; MergeMCPServers ne
	// mute pas le slice partagé de l'agent d'origine).
	if s.matchEmail != nil {
		matched := s.personas.Resolve(sess.ProjectID, func(pattern string) bool {
			return s.matchEmail(user.Email, pattern)
		})
		agent.SystemPrompt = model.AugmentSystemPrompt(agent.SystemPrompt, matched.Prompts())
		agent.MCPServers = model.MergeMCPServers(agent.MCPServers, matched.MCPServers())
	}

	ctx = port.WithMCPIdentity(ctx, port.MCPIdentity{
		SessionID:       fmt.Sprintf("%d", sessionID),
		UserEmail:       user.Email,
		UserDisplayName: user.DisplayName,
	})

	history, err := s.llmContext(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	// Le déclenchement du résumé se mesure sur les seuls échanges : compter les
	// tours d'outils y ferait basculer une conversation courte dès qu'elle
	// mobilise beaucoup d'outils, alors que le résumé porte sur les messages.
	conversation := model.ConversationOnly(history)
	if len(conversation) > summarizeMinMessages {
		older := conversation[:len(conversation)-summarizeKeepRecent]
		summaryText, err := chatAgent.Summarize(ctx, agent, older)
		if err == nil && summaryText != "" {
			summaryTime := older[len(older)-1].CreatedAt.Add(time.Millisecond)
			summaryMsg := &model.Message{SessionID: sessionID, Role: model.MessageRoleSummary, Content: summaryText, CreatedAt: summaryTime}
			if err := s.messages.Save(ctx, summaryMsg); err == nil {
				history, err = s.llmContext(ctx, sessionID)
				if err != nil {
					return nil, err
				}
			}
		}
		// Échec de résumé : on poursuit avec l'historique complet plutôt que
		// de bloquer la conversation (dégradé acceptable).
	}

	return chatAgent.StreamReply(ctx, agent, history)
}

// LastAssistantReply retourne la dernière réponse de l'agent lorsqu'elle clôt
// déjà la conversation, nil sinon — autrement dit : y a-t-il encore une réponse
// à générer pour cette session ?
//
// Sert à la reprise d'un flux SSE après coupure réseau (cf.
// handler.StreamReply) : la génération interrompue a pu aboutir malgré la perte
// de la connexion, et la relancer coûterait une seconde fois ce qu'elle a
// coûté. Un échec ne laissant aucune trace en base (cf. FinalizeReply), le
// dernier message reste celui de l'utilisateur dans ce cas — la relance
// légitime, elle, n'est pas court-circuitée.
func (s *ChatService) LastAssistantReply(ctx context.Context, sessionID model.SessionID, userID model.UserID) (*model.Message, error) {
	if _, err := getOwnedSession(ctx, s.sessions, sessionID, userID); err != nil {
		return nil, err
	}

	messages, err := s.messages.ListBySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if len(messages) == 0 {
		return nil, nil
	}
	// Les tours d'outils sont persistés avant la réponse qu'ils ont servie
	// (cf. FinalizeReply) : le dernier message d'une génération aboutie est
	// donc bien la réponse elle-même.
	last := messages[len(messages)-1]
	if last.Role != model.MessageRoleAssistant {
		return nil, nil
	}
	return last, nil
}

// FinalizeReply persiste la réponse complète de l'agent une fois le
// streaming terminé. reasoning porte le raisonnement éventuel exposé par le
// modèle (vide sinon) — stocké à part du contenu, pour affichage seulement.
//
// toolTurns porte les allers-retours outil↔LLM résolus pendant la génération
// (cf. port.ChatChunk.ToolTurn), persistés avant la réponse et dans leur ordre
// d'apparition : c'est ce qui permet à l'agent de retrouver, aux tours
// suivants, ce que ses outils ont réellement retourné. Ils ne sont enregistrés
// qu'ici, avec la réponse : une génération qui échoue ne laisse donc aucune
// trace partielle, et le retry repart d'un historique propre. Seul l'arrêt
// demandé par l'utilisateur finalise malgré tout ce qui a été produit — ce
// qu'il a lu à l'écran doit rester dans la conversation (cf.
// handler.StreamReply).
func (s *ChatService) FinalizeReply(ctx context.Context, sessionID model.SessionID, content, reasoning string, toolTurns []model.Message) error {
	for i := range toolTurns {
		turn := toolTurns[i]
		turn.SessionID = sessionID
		turn.CreatedAt = time.Now()
		if err := s.messages.Save(ctx, &turn); err != nil {
			// Perdre un tour d'outil dégrade la mémoire de l'agent mais ne doit
			// pas coûter la réponse elle-même : on journalise et on poursuit.
			slog.ErrorContext(ctx, "persistance d'un tour d'outil", "session_id", sessionID, "error", err)
		}
	}

	msg := &model.Message{SessionID: sessionID, Role: model.MessageRoleAssistant, Content: content, Reasoning: reasoning, CreatedAt: time.Now()}
	if err := s.messages.Save(ctx, msg); err != nil {
		return err
	}

	sess, err := s.sessions.FindByID(ctx, sessionID)
	if err != nil || sess == nil {
		return err
	}
	sess.UpdatedAt = time.Now()
	return s.sessions.Save(ctx, sess)
}

// Project retourne le projet par ID, pour les besoins d'affichage (titre,
// rôle…) côté handler.
func (s *ChatService) Project(projectID model.ProjectID) (model.Project, bool) {
	p, ok := s.projects[projectID]
	return p, ok
}

// LastVisitedProject retourne le projet de la session la plus récemment
// active de userID, tous projets confondus — utilisé pour reprendre
// l'utilisateur sur son dernier projet à la connexion. ok est faux si
// l'utilisateur n'a encore aucune session.
func (s *ChatService) LastVisitedProject(ctx context.Context, userID model.UserID) (model.ProjectID, bool, error) {
	sess, err := s.sessions.FindMostRecentByUser(ctx, userID)
	if err != nil {
		return "", false, err
	}
	if sess == nil {
		return "", false, nil
	}
	return sess.ProjectID, true, nil
}
