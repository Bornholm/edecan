package port

import (
	"context"
	"time"

	"edecan/internal/core/model"
)

// MagicLinkMail porte les données injectées dans les gabarits du courriel de
// connexion (cf. internal/infra/mail).
type MagicLinkMail struct {
	// To est l'adresse destinataire — celle qui a été saisie sur la page de
	// connexion, et dont l'appartenance à un projet est déjà vérifiée.
	To string
	// URL est le lien absolu à usage unique.
	URL string
	// ExpiresAt permet d'annoncer l'échéance du lien dans le message.
	ExpiresAt time.Time
	// Lang est le code de langue de l'interface au moment de la demande
	// (« fr », « en », « es ») — le courriel part dans la langue de la page
	// de connexion utilisée, la seule préférence connue du destinataire.
	Lang string
}

// MagicLinkMailer expédie le courriel portant le lien de connexion.
// L'implémentation SMTP vit dans internal/infra/mail.
type MagicLinkMailer interface {
	SendMagicLink(ctx context.Context, mail MagicLinkMail) error
}

// TicketUpdateMail porte les données du courriel qui prévient un demandeur
// qu'il s'est passé quelque chose sur son ticket.
type TicketUpdateMail struct {
	To    string
	Lang  string
	Ref   model.TicketRef
	Title string
	// URL est l'adresse absolue du ticket dans edecán.
	URL string
	// Replies sont les nouvelles réponses, de la plus ancienne à la plus
	// récente. Closed indique que le ticket vient d'être clôturé. L'un des deux
	// au moins est renseigné.
	Replies []TicketReply
	Closed  bool
}

// TicketReply est une réponse du support citée dans le courriel.
type TicketReply struct {
	Author string
	Body   string // Markdown
}

// TicketUpdateMailer expédie ce courriel. L'implémentation SMTP vit dans
// internal/infra/mail.
type TicketUpdateMailer interface {
	SendTicketUpdate(ctx context.Context, mail TicketUpdateMail) error
}

// ReportMail porte les données du courriel qui prévient un administrateur du
// signalement d'une conversation.
type ReportMail struct {
	To            string
	ReporterName  string
	ReporterEmail string
	Project       string
	// Title est le titre de la conversation, vide si elle n'en a pas.
	Title   string
	Comment string
	// URL est l'adresse absolue de téléchargement, valable jusqu'à ExpiresAt.
	URL       string
	ExpiresAt time.Time
}

// ReportMailer expédie ce courriel. L'implémentation SMTP vit dans
// internal/infra/mail.
type ReportMailer interface {
	SendReport(ctx context.Context, mail ReportMail) error
}
