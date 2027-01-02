package mail

import (
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"

	"edecan/internal/core/port"
)

func TestComposeReport(t *testing.T) {
	m := NewSMTPMailer(Config{From: "support@example.test", Brand: "edecán"})
	raw, err := m.composeReport(port.ReportMail{
		To: "admin@example.test", ReporterName: "Camille", ReporterEmail: "camille@example.test",
		Project: "Application", Title: "Export\r\nBcc: autre@example.test",
		Comment:   "Réponse <b>fausse</b>",
		URL:       "https://edecan.test/reports/abc",
		ExpiresAt: time.Date(2027, 4, 1, 12, 0, 0, 0, time.Local),
	})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Bcc") != "" {
		t.Error("le titre de la conversation a injecté un en-tête")
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || !strings.HasPrefix(subject, "Conversation signalée sur edecán : Export") {
		t.Errorf("objet = %q, erreur = %v", subject, err)
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(msg.Body, params["boundary"])
	for _, comment := range []string{"Réponse <b>fausse</b>", "Réponse &lt;b&gt;fausse&lt;/b&gt;"} {
		part, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{comment, "Camille (camille@example.test)", "Application", "https://edecan.test/reports/abc", "01/04/2027"} {
			if !strings.Contains(string(content), want) {
				t.Errorf("%s : %q absent de\n%s", part.Header.Get("Content-Type"), want, content)
			}
		}
	}
}
