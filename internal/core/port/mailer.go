package port

import (
	"context"
	"time"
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
