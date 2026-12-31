package model

import (
	"strings"
	"time"
)

// SessionStatus est l'état d'une session de chat.
type SessionStatus string

const (
	SessionStatusActive SessionStatus = "active"
)

// Session est une conversation persistée entre un User et l'agent LLM d'un
// projet (SPEC §Glossaire, §Data Requirements).
type Session struct {
	ID        SessionID
	ProjectID ProjectID
	UserID    UserID
	// Title est le titre de la conversation, vide tant qu'aucun n'a été rédigé
	// par l'agent ou saisi par l'utilisateur.
	Title string
	// Excerpt est le début du premier message de l'utilisateur, renseigné par
	// les listes pour les sessions sans titre. Jamais persisté.
	Excerpt            string
	Status             SessionStatus
	ConvertedTicketRef *TicketRef // non nul ⇒ "A donné lieu au ticket #N" ; reste éditable.
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// SessionMatch est une session répondant à une recherche. Message est le passage
// trouvé dans le message qui y répond le mieux, vide si seul le titre ou le
// ticket y répond.
type SessionMatch struct {
	Session Session
	Message string
}

// MaxSessionTitleLength borne la longueur d'un titre, en caractères.
const MaxSessionTitleLength = 120

// DisplayTitle retourne de quoi reconnaître la conversation : son titre, à
// défaut le début de la première question posée, sinon une chaîne vide.
func (s Session) DisplayTitle() string {
	if s.Title != "" {
		return s.Title
	}
	return s.Excerpt
}

// NormalizeSessionTitle ramène un titre à une seule ligne, sans espaces
// superflus, et le borne à MaxSessionTitleLength.
func NormalizeSessionTitle(title string) string {
	return Truncate(strings.Join(strings.Fields(title), " "), MaxSessionTitleLength)
}

// Truncate coupe s à max caractères au plus, de préférence entre deux mots, et
// signale la coupe par des points de suspension.
func Truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	cut := string(runes[:max-1])
	// Un mot plus long que la moitié de la borne (URL, identifiant) est coupé :
	// reculer jusqu'à l'espace précédent ne laisserait presque rien.
	if i := strings.LastIndexByte(cut, ' '); i > len(cut)/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:.") + "…"
}

// HasBeenConvertedToTicket indique si la session a fait l'objet d'un handover.
func (s Session) HasBeenConvertedToTicket() bool {
	return s.ConvertedTicketRef != nil
}

// LinkTicket enregistre la référence du ticket issu du handover de cette
// session. La session reste éditable (SPEC §Handover, point 19).
func (s *Session) LinkTicket(ref TicketRef) {
	s.ConvertedTicketRef = &ref
}

// UnlinkTicket retire le lien vers le ticket — utilisé quand la référence
// locale d'un ticket supprimé côté backend est purgée (cf.
// TicketService.DeleteMapping) : la session redevient une simple conversation,
// de nouveau supprimable et sans lien mort vers un ticket disparu.
func (s *Session) UnlinkTicket() {
	s.ConvertedTicketRef = nil
}
