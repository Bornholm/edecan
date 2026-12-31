package mail

import (
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"

	"edecan/internal/core/port"
)

func TestComposeTicketUpdate(t *testing.T) {
	m := NewSMTPMailer(Config{From: "support@example.test", Brand: "edecán"})
	raw, err := m.composeTicketUpdate(port.TicketUpdateMail{
		To: "camille@example.test", Lang: "fr", Ref: "7",
		Title:   "Export\r\nBcc: autre@example.test",
		URL:     "https://edecan.test/projects/p/tickets/7",
		Replies: []port.TicketReply{{Author: "Sacha", Body: "<script>x</script>\nCorrigé à midi " + strings.Repeat("é", 3000)}},
		Closed:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("Bcc") != "" {
		t.Error("le titre du ticket a injecté un en-tête")
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || !strings.HasPrefix(subject, "Réponse et clôture de votre ticket #7 : Export") {
		t.Errorf("objet = %q, erreur = %v", subject, err)
	}

	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(msg.Body, params["boundary"])
	for _, kind := range []string{"text/plain", "text/html"} {
		part, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		text := string(content)
		if !strings.HasPrefix(part.Header.Get("Content-Type"), kind) {
			t.Fatalf("partie %s attendue, obtenu %s", kind, part.Header.Get("Content-Type"))
		}
		for _, want := range []string{"Sacha", "Corrigé à midi", "…", "https://edecan.test/projects/p/tickets/7"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s : %q absent", kind, want)
			}
		}
		if strings.Count(text, "é") > maxQuotedReply+50 {
			t.Errorf("%s : réponse citée en entier", kind)
		}
		if kind == "text/html" && strings.Contains(text, "<script>") {
			t.Error("réponse non échappée dans le HTML")
		}
	}
}
