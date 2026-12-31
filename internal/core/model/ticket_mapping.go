package model

import "time"

// TicketMapping est l'autorité locale de correspondance entre une session,
// un utilisateur demandeur et un ticket du backend externe
// (SPEC §Data Requirements). C'est elle — et non les métadonnées inscrites
// dans le corps de l'issue — qui fait foi en cas de divergence
// (SPEC §Edge Cases : corps d'issue édité/supprimé dans Gitea).
type TicketMapping struct {
	ID              TicketMappingID
	ProjectID       ProjectID
	TicketBackendID TicketBackendID
	Ref             TicketRef
	RequesterID     UserID
	SessionID       *SessionID // nul pour une création directe de ticket
	CreatedAt       time.Time
	// Lang est la langue du demandeur lors de la création du ticket (« fr »,
	// « en », « es »), dans laquelle lui écrire. Vide ⇒ langue par défaut.
	Lang     string
	FollowUp TicketFollowUp
}

// TicketFollowUp est ce que le demandeur sait déjà de son ticket : l'état et la
// dernière réponse connus, à partir desquels se décide l'envoi d'un courriel
// (cf. service.TicketNotifier). Aucun contenu de ticket n'y figure.
type TicketFollowUp struct {
	// Status est le dernier état connu. Vide ⇒ ticket jamais relevé.
	Status TicketStatus
	// StatusRevision augmente chaque fois que le demandeur change lui-même
	// l'état de son ticket : un relevé commencé avant ne l'écrase pas.
	StatusRevision int
	// LastCommentID est le dernier commentaire relevé, LastCommentAt sa date —
	// qui prend le relais si ce commentaire a été supprimé depuis.
	LastCommentID string
	LastCommentAt time.Time
	// CheckedAt est la date jusqu'à laquelle les changements ont été relevés.
	CheckedAt time.Time
}

// NewComments retourne les commentaires de t que le suivi n'a pas encore
// relevés, dans l'ordre du ticket.
func (f TicketFollowUp) NewComments(t *Ticket) []Comment {
	if f.LastCommentID == "" {
		return t.Comments
	}
	for i, c := range t.Comments {
		if c.ID == f.LastCommentID {
			return t.Comments[i+1:]
		}
	}
	for i, c := range t.Comments {
		if c.CreatedAt.After(f.LastCommentAt) {
			return t.Comments[i:]
		}
	}
	return nil
}

// Advance retourne le suivi une fois t entièrement relevé, à la date at.
func (f TicketFollowUp) Advance(t *Ticket, at time.Time) TicketFollowUp {
	next := TicketFollowUp{Status: t.Status, CheckedAt: at}
	if n := len(t.Comments); n > 0 {
		next.LastCommentID, next.LastCommentAt = t.Comments[n-1].ID, t.Comments[n-1].CreatedAt
	}
	return next
}
