package port

import (
	"context"
	"time"

	"edecan/internal/core/model"
)

// UserRepository persiste le cache local d'identité OIDC.
type UserRepository interface {
	FindByID(ctx context.Context, id model.UserID) (*model.User, error)
	// FindByOIDCSubject résout un utilisateur par IdP + subject — clé stable
	// recommandée pour la réconciliation d'identité multi-IdP
	// (SPEC §Open Questions, point 4).
	FindByOIDCSubject(ctx context.Context, idpName, subject string) (*model.User, error)
	Save(ctx context.Context, u *model.User) error
}

// MagicLinkRepository persiste les jetons de connexion par courriel. La
// résolution se fait exclusivement par condensat (FindByTokenHash) : le jeton
// en clair n'est jamais stocké (cf. model.MagicLink).
type MagicLinkRepository interface {
	Save(ctx context.Context, l *model.MagicLink) error
	FindByTokenHash(ctx context.Context, tokenHash string) (*model.MagicLink, error)
	// DeleteExpired purge les jetons expirés avant before — appelé à chaque
	// demande de lien pour que la table ne croisse pas indéfiniment.
	DeleteExpired(ctx context.Context, before time.Time) error
}

// SessionRepository persiste les sessions de chat. Toute méthode de liste ou
// de lecture DOIT filtrer par utilisateur au niveau de la requête — le
// cloisonnement ne doit jamais reposer sur un filtrage applicatif a
// posteriori (cf. PLAN.md §Phase 1, points d'attention sécurité).
type SessionRepository interface {
	Save(ctx context.Context, s *model.Session) error
	FindByID(ctx context.Context, id model.SessionID) (*model.Session, error)
	// ListByUserAndProject retourne les sessions de u dans p, de la plus
	// récemment active à la plus ancienne. Excerpt est renseigné sur celles qui
	// n'ont pas de titre.
	ListByUserAndProject(ctx context.Context, u model.UserID, p model.ProjectID) ([]*model.Session, error)
	// FindMostRecentByUser retourne la session la plus récemment mise à jour
	// de u, tous projets confondus — utilisé pour reprendre l'utilisateur sur
	// son dernier projet actif à la connexion. Retourne (nil, nil) si
	// l'utilisateur n'a encore aucune session.
	FindMostRecentByUser(ctx context.Context, u model.UserID) (*model.Session, error)
	// SearchByUserAndProject retourne les limit sessions de u dans p, les plus
	// récemment actives d'abord, dont le titre, les messages visibles ou le
	// numéro de ticket répondent à chacun des mots — sous leur forme de
	// comparaison, cf. textsearch.Words.
	SearchByUserAndProject(ctx context.Context, u model.UserID, p model.ProjectID, words []string, limit int) ([]*model.SessionMatch, error)
	// SetTitle remplace le titre de la session id si elle appartient à u. Avec
	// onlyIfEmpty, un titre déjà présent est conservé : la condition est posée
	// dans la requête, un titre saisi pendant qu'un autre est en cours de
	// rédaction ne pouvant donc pas être écrasé. Le titre est alors tenu pour
	// rédigé par l'agent, sinon pour saisi (cf. ClearAutoTitle). La date de dernière activité
	// n'est pas modifiée. Retourne faux si aucune session n'a été modifiée.
	//
	// C'est la seule façon de changer le titre d'une session existante : Save ne
	// l'écrit qu'à la création, pour ne pas rétablir un titre périmé.
	SetTitle(ctx context.Context, id model.SessionID, u model.UserID, title string, onlyIfEmpty bool) (bool, error)
	// ClearAutoTitle retire le titre de la session id, si elle appartient à u et
	// si ce titre a été rédigé par l'agent. Un titre saisi est conservé.
	ClearAutoTitle(ctx context.Context, id model.SessionID, u model.UserID) error
	// Delete supprime définitivement la session. L'appelant (couche service)
	// DOIT avoir vérifié la propriété au préalable.
	Delete(ctx context.Context, id model.SessionID) error
}

// MessageRepository persiste les messages d'une session.
type MessageRepository interface {
	Save(ctx context.Context, m *model.Message) error
	ListBySession(ctx context.Context, sessionID model.SessionID) ([]*model.Message, error)
	// FindByID retourne le message id, ou (nil, nil) s'il n'existe pas. Le
	// message porte sa SessionID : c'est à l'appelant (couche service) de
	// vérifier qu'elle correspond bien à une session possédée par
	// l'utilisateur avant d'exposer ou de modifier quoi que ce soit.
	FindByID(ctx context.Context, id model.MessageID) (*model.Message, error)
	// DeleteAfter supprime tous les messages de sessionID postérieurs à from —
	// utilisé lors de la réédition d'un message, qui rembobine la conversation
	// à ce point (cf. ChatService.EditUserMessage). L'ordre est celui de
	// ListBySession (horodatage, puis identifiant pour départager les ex æquo
	// d'un même tour d'outils) ; from lui-même est conservé.
	DeleteAfter(ctx context.Context, sessionID model.SessionID, from *model.Message) error
	// DeleteBySession supprime tous les messages de sessionID — utilisé lors
	// de la suppression d'une session (cf. SessionRepository.Delete).
	DeleteBySession(ctx context.Context, sessionID model.SessionID) error
}

// MessageAttachmentRepository persiste les métadonnées des fichiers joints par
// l'utilisateur à ses messages. Le contenu binaire, lui, vit dans un
// AttachmentStore, dont la référence opaque sert d'adresse publique.
//
// Comme pour MessageRepository, le cloisonnement par utilisateur est de la
// responsabilité de l'appelant (couche service), qui vérifie la propriété de la
// session porteuse avant toute lecture ou écriture.
type MessageAttachmentRepository interface {
	Save(ctx context.Context, a *model.MessageAttachment) error
	// ListByMessages retourne les pièces jointes des messages désignés, triées
	// chronologiquement. Une seule requête pour tout un fil : hydrater message
	// par message multiplierait les allers-retours à chaque affichage.
	ListByMessages(ctx context.Context, ids []model.MessageID) ([]*model.MessageAttachment, error)
	// ListBySession retourne toutes les pièces jointes d'une session, dans
	// l'ordre où elles ont été jointes — c'est ce qui alimente le ticket lors
	// d'un handover.
	ListBySession(ctx context.Context, sessionID model.SessionID) ([]*model.MessageAttachment, error)
	// FindByRef résout une pièce jointe par sa référence publique. Retourne
	// (nil, nil) lorsqu'aucune ne correspond — c'est l'appelant qui décide du
	// code de réponse, sans distinguer l'inexistant de l'interdit.
	FindByRef(ctx context.Context, ref model.AttachmentRef) (*model.MessageAttachment, error)
	// DeleteByMessages supprime les pièces jointes des messages désignés —
	// utilisé lorsqu'une réédition rembobine la conversation
	// (cf. ChatService.EditUserMessage).
	DeleteByMessages(ctx context.Context, ids []model.MessageID) error
	// DeleteBySession supprime les pièces jointes d'une session — utilisé lors
	// de la suppression de celle-ci (cf. SessionRepository.Delete).
	DeleteBySession(ctx context.Context, sessionID model.SessionID) error
}

// TicketMappingRepository persiste l'autorité de correspondance
// session ↔ issue ↔ user. Contrainte d'unicité : (backend_id, ref).
type TicketMappingRepository interface {
	Save(ctx context.Context, m *model.TicketMapping) error
	FindByRef(ctx context.Context, backendID model.TicketBackendID, ref model.TicketRef) (*model.TicketMapping, error)
	// ListByProjectAndUser retourne les mappings visibles par u dans le
	// projet p. Un Support voit tous les mappings du projet, un User
	// uniquement les siens (SPEC §Tickets, point 28) — ce filtrage est
	// appliqué par l'appelant (couche service), pas par cette interface.
	ListByProjectAndUser(ctx context.Context, p model.ProjectID, u model.UserID) ([]*model.TicketMapping, error)
	ListByProject(ctx context.Context, p model.ProjectID) ([]*model.TicketMapping, error)
	// ListByBackend retourne tous les mappings d'un backend, sans filtre
	// d'utilisateur : réservé au suivi des tickets (cf. service.TicketNotifier),
	// jamais à une requête d'utilisateur.
	ListByBackend(ctx context.Context, backendID model.TicketBackendID) ([]*model.TicketMapping, error)
	// SaveFollowUp enregistre le suivi du mapping. L'état du ticket n'est écrit
	// que si revision, lue au début du relevé, est toujours la sienne : le
	// demandeur a pu le changer depuis (cf. SetKnownStatus).
	SaveFollowUp(ctx context.Context, id model.TicketMappingID, revision int, f model.TicketFollowUp) error
	// SetKnownStatus change l'état suivi du ticket et sa révision, sans toucher
	// au reste du suivi.
	SetKnownStatus(ctx context.Context, id model.TicketMappingID, status model.TicketStatus) error
	// MarkChecked date d'un seul coup le relevé des mappings sans changement.
	MarkChecked(ctx context.Context, ids []model.TicketMappingID, at time.Time) error
	// Delete supprime définitivement le mapping — utilisé pour purger la
	// référence locale d'un ticket supprimé côté backend (SPEC §Edge Cases :
	// mapping orphelin). L'appelant (couche service) DOIT avoir vérifié
	// l'autorisation au préalable.
	Delete(ctx context.Context, id model.TicketMappingID) error
}

// ShareRepository persiste les partages publics de conversation. La résolution
// par jeton (FindByToken) est la seule voie d'accès de la route publique — elle
// ne filtre pas par utilisateur (partage anonyme), mais la couche service
// refuse les partages révoqués et borne l'instantané. La création et la
// révocation, elles, passent par un contrôle de propriété de session côté
// service (jamais dans ce repository).
type ShareRepository interface {
	Save(ctx context.Context, s *model.SharedConversation) error
	FindByToken(ctx context.Context, token model.ShareToken) (*model.SharedConversation, error)
	// FindActiveBySession retourne le partage actif (non révoqué) de la session,
	// ou (nil, nil) s'il n'en existe aucun — permet de réutiliser un lien
	// existant plutôt que d'en multiplier (idempotence côté service).
	FindActiveBySession(ctx context.Context, sessionID model.SessionID) (*model.SharedConversation, error)
}

// ReportRepository persiste les signalements de conversation. Il ne filtre pas
// par utilisateur : la couche service réserve leur lecture aux administrateurs
// désignés, et leur création au propriétaire de la session.
type ReportRepository interface {
	Save(ctx context.Context, r *model.ConversationReport) error
	// FindByToken retourne (nil, nil) si aucun signalement ne correspond.
	FindByToken(ctx context.Context, token string) (*model.ConversationReport, error)
	Delete(ctx context.Context, id model.ReportID) error
	// DeleteBefore efface les signalements antérieurs à before.
	DeleteBefore(ctx context.Context, before time.Time) error
}
