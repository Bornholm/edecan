package mail

import (
	"context"
	"strings"

	"edecan/internal/core/port"
	"edecan/internal/i18n"
)

// Bornes, en caractères, de ce qui est cité dans le courriel : il annonce une
// réponse, le ticket reste l'endroit où la lire en entier.
const (
	maxQuotedReply = 2000
	maxQuotedTitle = 120
)

var _ port.TicketUpdateMailer = (*SMTPMailer)(nil)

// SendTicketUpdate prévient un demandeur d'une réponse ou de la clôture de son
// ticket.
func (m *SMTPMailer) SendTicketUpdate(ctx context.Context, msg port.TicketUpdateMail) error {
	body, err := m.composeTicketUpdate(msg)
	if err != nil {
		return err
	}
	return m.send(ctx, msg.To, body)
}

type ticketUpdateData struct {
	port.TicketUpdateMail
	Intro string
	Brand string
}

func (m *SMTPMailer) composeTicketUpdate(msg port.TicketUpdateMail) ([]byte, error) {
	ctx := langContext(msg.Lang)

	kind := "reply"
	switch {
	case msg.Closed && len(msg.Replies) > 0:
		kind = "reply_closed"
	case msg.Closed:
		kind = "closed"
	}

	msg.Title = truncate(msg.Title, maxQuotedTitle)
	replies := make([]port.TicketReply, len(msg.Replies))
	for i, r := range msg.Replies {
		replies[i] = port.TicketReply{Author: r.Author, Body: truncate(strings.TrimSpace(r.Body), maxQuotedReply)}
	}
	msg.Replies = replies

	subject := i18n.T(ctx, "mail.ticket."+kind+".subject", "Ref", string(msg.Ref), "Title", msg.Title)
	return m.render(ctx, msg.To, subject, "ticket_update", ticketUpdateData{
		TicketUpdateMail: msg,
		Intro:            i18n.T(ctx, "mail.ticket."+kind+".intro", "Ref", string(msg.Ref)),
		Brand:            m.cfg.Brand,
	})
}

func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return strings.TrimSpace(string(runes[:max])) + "…"
}
