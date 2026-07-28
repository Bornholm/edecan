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
	"edecan/internal/i18n"
)

// TestComposeProduitLesDeuxRepresentations vérifie que le message est bien un
// multipart/alternative portant le texte pur puis le HTML, tous deux
// contenant le lien, et que les accents survivent à l'encodage.
func TestComposeProduitLesDeuxRepresentations(t *testing.T) {
	m := NewSMTPMailer(Config{
		Host:     "smtp.exemple.com",
		Port:     587,
		From:     "support@exemple.com",
		FromName: i18n.Static("Support edecán"),
		Brand:    "edecán",
	})

	link := "https://edecan.exemple.com/auth/magic-link/callback?token=abc123"
	raw, err := m.compose(port.MagicLinkMail{
		To:        "membre@exemple.com",
		URL:       link,
		ExpiresAt: time.Date(2026, 7, 28, 18, 30, 0, 0, time.Local),
		Lang:      "fr",
	})
	if err != nil {
		t.Fatalf("compose: %v", err)
	}

	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("message illisible: %v", err)
	}

	// L'objet contient un accent : il doit être encodé, et redécodable.
	subj, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		t.Fatalf("décodage de l'objet: %v", err)
	}
	const wantSubject = "Votre lien de connexion à edecán"
	if subj != wantSubject {
		t.Errorf("objet = %q, attendu %q", subj, wantSubject)
	}

	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("Content-Type illisible: %v", err)
	}
	if mediaType != "multipart/alternative" {
		t.Fatalf("Content-Type = %q, attendu multipart/alternative", mediaType)
	}

	mr := multipart.NewReader(msg.Body, params["boundary"])
	var types []string
	var bodies []string
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		// NextPart décode déjà quoted-printable.
		body, err := io.ReadAll(part)
		if err != nil {
			t.Fatalf("lecture de la partie: %v", err)
		}
		types = append(types, part.Header.Get("Content-Type"))
		bodies = append(bodies, string(body))
	}

	want := []string{"text/plain; charset=utf-8", "text/html; charset=utf-8"}
	if len(types) != 2 || types[0] != want[0] || types[1] != want[1] {
		t.Fatalf("parties = %v, attendu %v", types, want)
	}
	for i, body := range bodies {
		if !strings.Contains(body, link) {
			t.Errorf("partie %s: lien absent", types[i])
		}
		if !strings.Contains(body, "28/07/2026 18:30") {
			t.Errorf("partie %s: échéance absente ou mal formatée", types[i])
		}
		if !strings.Contains(body, "edecán") {
			t.Errorf("partie %s: accents perdus à l'encodage", types[i])
		}
	}
}

// TestTLSConfigSuitLaConfiguration vérifie que l'option de tolérance TLS est
// bien répercutée, et qu'elle reste désactivée par défaut — le nom d'hôte
// devant toujours être renseigné pour SNI.
func TestTLSConfigSuitLaConfiguration(t *testing.T) {
	strict := Config{Host: "smtp.exemple.com"}.tlsConfig()
	if strict.InsecureSkipVerify {
		t.Error("vérification du certificat désactivée par défaut")
	}
	if strict.ServerName != "smtp.exemple.com" {
		t.Errorf("ServerName = %q, attendu smtp.exemple.com", strict.ServerName)
	}

	lax := Config{Host: "smtp.exemple.com", InsecureSkipVerify: true}.tlsConfig()
	if !lax.InsecureSkipVerify {
		t.Error("insecure_skip_verify non répercuté")
	}
}

// TestSubjectPersonnalise vérifie qu'un objet configuré remplace le défaut et
// survit à l'encodage d'en-tête, accents compris.
func TestSubjectPersonnalise(t *testing.T) {
	const want = "Accès au support Cadoles — votre lien"
	m := NewSMTPMailer(Config{Host: "smtp.exemple.com", From: "support@exemple.com", Subject: i18n.Static(want)})

	raw, err := m.compose(port.MagicLinkMail{
		To:        "membre@exemple.com",
		URL:       "https://edecan.exemple.com/auth/magic-link/callback?token=abc",
		ExpiresAt: time.Now(),
	})
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("message illisible: %v", err)
	}
	got, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		t.Fatalf("décodage de l'objet: %v", err)
	}
	if got != want {
		t.Errorf("objet = %q, attendu %q", got, want)
	}
}
