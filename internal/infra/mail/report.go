package mail

import (
	"context"
	"strings"

	"edecan/internal/core/port"
	"edecan/internal/i18n"
)

var _ port.ReportMailer = (*SMTPMailer)(nil)

// SendReport prévient un administrateur du signalement d'une conversation.
func (m *SMTPMailer) SendReport(ctx context.Context, msg port.ReportMail) error {
	body, err := m.composeReport(msg)
	if err != nil {
		return err
	}
	return m.send(ctx, msg.To, body)
}

type reportData struct {
	port.ReportMail
	Reporter  string
	ExpiresOn string
	Brand     string
}

func (m *SMTPMailer) composeReport(msg port.ReportMail) ([]byte, error) {
	// La langue du destinataire n'est pas connue : celle de l'auteur du
	// signalement n'a pas de raison d'être la sienne.
	ctx := langContext("")

	if msg.Title == "" {
		msg.Title = i18n.T(ctx, "mail.report.untitled")
	}
	msg.Title = truncate(msg.Title, maxQuotedTitle)
	reporter := msg.ReporterEmail
	if name := strings.TrimSpace(msg.ReporterName); name != "" && name != msg.ReporterEmail {
		reporter = name + " (" + msg.ReporterEmail + ")"
	}
	subject := i18n.T(ctx, "mail.report.subject", "Brand", m.cfg.Brand, "Title", msg.Title)
	return m.render(ctx, msg.To, subject, "report", reportData{
		ReportMail: msg,
		Reporter:   reporter,
		ExpiresOn:  msg.ExpiresAt.Local().Format(i18n.T(ctx, "format.datetime")),
		Brand:      m.cfg.Brand,
	})
}
