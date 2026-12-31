package mail

import (
	"context"

	"edecan/internal/core/port"
	"edecan/internal/i18n"
)

var _ port.MagicLinkMailer = (*SMTPMailer)(nil)

// SendMagicLink compose le message multipart/alternative (texte pur + HTML)
// et l'expédie.
func (m *SMTPMailer) SendMagicLink(ctx context.Context, msg port.MagicLinkMail) error {
	body, err := m.compose(msg)
	if err != nil {
		return err
	}
	return m.send(ctx, msg.To, body)
}

// magicLinkData est le jeu de données exposé aux deux gabarits — l'échéance y
// est déjà formatée, un gabarit n'a pas à connaître de layout Go. Brand est
// l'enseigne configurée (branding.title).
type magicLinkData struct {
	To        string
	URL       string
	ExpiresAt string
	Brand     string
}

func (m *SMTPMailer) compose(msg port.MagicLinkMail) ([]byte, error) {
	ctx := langContext(msg.Lang)
	return m.render(ctx, msg.To, m.cfg.subject(ctx), "magic_link", magicLinkData{
		To:        msg.To,
		URL:       msg.URL,
		ExpiresAt: msg.ExpiresAt.Local().Format(i18n.T(ctx, "format.datetime")),
		Brand:     m.cfg.Brand,
	})
}
