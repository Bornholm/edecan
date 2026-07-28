package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

// fakeMagicLinkRepo est un port.MagicLinkRepository en mémoire.
type fakeMagicLinkRepo struct {
	mu     sync.Mutex
	links  []*model.MagicLink
	nextID model.MagicLinkID
}

func (r *fakeMagicLinkRepo) Save(ctx context.Context, l *model.MagicLink) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l.ID == 0 {
		r.nextID++
		l.ID = r.nextID
		r.links = append(r.links, l)
	}
	return nil
}

func (r *fakeMagicLinkRepo) FindByTokenHash(ctx context.Context, hash string) (*model.MagicLink, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.links {
		if l.TokenHash == hash {
			return l, nil
		}
	}
	return nil, nil
}

func (r *fakeMagicLinkRepo) DeleteExpired(ctx context.Context, before time.Time) error { return nil }

// fakeMailer capture le dernier courriel « expédié ». sent est refermé à
// l'envoi : RequestLink expédie en arrière-plan (cf. son commentaire), le test
// doit donc attendre le passage du goroutine.
type fakeMailer struct {
	mu   sync.Mutex
	mail port.MagicLinkMail
	sent chan struct{}
}

func newFakeMailer() *fakeMailer { return &fakeMailer{sent: make(chan struct{})} }

func (m *fakeMailer) SendMagicLink(ctx context.Context, mail port.MagicLinkMail) error {
	m.mu.Lock()
	m.mail = mail
	m.mu.Unlock()
	close(m.sent)
	return nil
}

// awaitSend attend l'envoi en arrière-plan et retourne le courriel expédié.
func (m *fakeMailer) awaitSend(t *testing.T) port.MagicLinkMail {
	t.Helper()
	select {
	case <-m.sent:
	case <-time.After(2 * time.Second):
		t.Fatal("aucun courriel expédié")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mail
}

// newTestService construit un MagicLinkService dont seul membre@exemple.com
// appartient à un projet.
func newTestService(t *testing.T) (*MagicLinkService, *fakeMagicLinkRepo, *fakeMailer) {
	t.Helper()
	repo := &fakeMagicLinkRepo{}
	mailer := newFakeMailer()
	isMember := func(email string) bool { return email == "membre@exemple.com" }
	svc := NewMagicLinkService(
		repo, mailer, isMember,
		"https://edecan.exemple.com",
		15*time.Minute,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	return svc, repo, mailer
}

// tokenFromURL extrait le jeton en clair du lien envoyé — le service ne le
// retourne jamais, il ne vit que dans le courriel.
func tokenFromURL(t *testing.T, url string) string {
	t.Helper()
	_, token, ok := strings.Cut(url, "token=")
	if !ok {
		t.Fatalf("lien sans jeton: %q", url)
	}
	return token
}

func TestRequestLinkEnvoieAuMembreDUnProjet(t *testing.T) {
	svc, repo, mailer := newTestService(t)

	if err := svc.RequestLink(context.Background(), "membre@exemple.com", "fr"); err != nil {
		t.Fatalf("RequestLink: %v", err)
	}

	mail := mailer.awaitSend(t)
	if mail.To != "membre@exemple.com" {
		t.Errorf("destinataire = %q, attendu membre@exemple.com", mail.To)
	}
	if !strings.HasPrefix(mail.URL, "https://edecan.exemple.com/auth/magic-link/callback?token=") {
		t.Errorf("lien inattendu: %q", mail.URL)
	}
	if len(repo.links) != 1 {
		t.Fatalf("%d lien(s) persisté(s), attendu 1", len(repo.links))
	}
	// Seul le condensat est conservé : le jeton en clair ne doit pas se
	// retrouver en base.
	if repo.links[0].TokenHash == tokenFromURL(t, mail.URL) {
		t.Error("le jeton est stocké en clair")
	}
}

func TestRequestLinkNEnvoieRienSansProjetCorrespondant(t *testing.T) {
	svc, repo, mailer := newTestService(t)

	// Aucune erreur : la réponse doit être indiscernable de celle d'une
	// adresse connue (pas d'oracle d'existence de compte).
	if err := svc.RequestLink(context.Background(), "inconnu@exemple.com", "fr"); err != nil {
		t.Fatalf("RequestLink: %v", err)
	}

	select {
	case <-mailer.sent:
		t.Fatal("un courriel a été expédié à une adresse hors projet")
	case <-time.After(100 * time.Millisecond):
	}
	if len(repo.links) != 0 {
		t.Errorf("%d lien(s) persisté(s), attendu 0", len(repo.links))
	}
}

func TestRequestLinkNormaliseLAdresse(t *testing.T) {
	svc, _, mailer := newTestService(t)

	// La casse et les espaces ne doivent pas empêcher la correspondance avec
	// les règles d'appartenance, qui comparent en minuscules.
	if err := svc.RequestLink(context.Background(), "  Membre@Exemple.COM ", "fr"); err != nil {
		t.Fatalf("RequestLink: %v", err)
	}
	if to := mailer.awaitSend(t).To; to != "membre@exemple.com" {
		t.Errorf("destinataire = %q, attendu membre@exemple.com", to)
	}
}

func TestConsumeRetourneLAdresseUneSeuleFois(t *testing.T) {
	svc, _, mailer := newTestService(t)
	if err := svc.RequestLink(context.Background(), "membre@exemple.com", "fr"); err != nil {
		t.Fatalf("RequestLink: %v", err)
	}
	token := tokenFromURL(t, mailer.awaitSend(t).URL)

	email, err := svc.Consume(context.Background(), token)
	if err != nil {
		t.Fatalf("Consume: %v", err)
	}
	if email != "membre@exemple.com" {
		t.Errorf("email = %q, attendu membre@exemple.com", email)
	}

	if _, err := svc.Consume(context.Background(), token); !errors.Is(err, ErrInvalidMagicLink) {
		t.Errorf("rejeu du lien: err = %v, attendu ErrInvalidMagicLink", err)
	}
}

func TestConsumeRefuseUnLienExpire(t *testing.T) {
	svc, repo, mailer := newTestService(t)
	if err := svc.RequestLink(context.Background(), "membre@exemple.com", "fr"); err != nil {
		t.Fatalf("RequestLink: %v", err)
	}
	token := tokenFromURL(t, mailer.awaitSend(t).URL)

	repo.links[0].ExpiresAt = time.Now().Add(-time.Second)

	if _, err := svc.Consume(context.Background(), token); !errors.Is(err, ErrInvalidMagicLink) {
		t.Errorf("err = %v, attendu ErrInvalidMagicLink", err)
	}
}

func TestConsumeRefuseUnJetonInconnu(t *testing.T) {
	svc, _, _ := newTestService(t)

	for _, token := range []string{"", "jeton-inexistant"} {
		if _, err := svc.Consume(context.Background(), token); !errors.Is(err, ErrInvalidMagicLink) {
			t.Errorf("token %q: err = %v, attendu ErrInvalidMagicLink", token, err)
		}
	}
}

func TestConsumeRefuseUneAdresseSortieDesProjets(t *testing.T) {
	repo := &fakeMagicLinkRepo{}
	mailer := newFakeMailer()
	// L'appartenance est révoquée entre l'émission et l'ouverture du lien —
	// la configuration a pu changer entretemps.
	member := true
	svc := NewMagicLinkService(
		repo, mailer, func(string) bool { return member },
		"https://edecan.exemple.com", 15*time.Minute,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)

	if err := svc.RequestLink(context.Background(), "membre@exemple.com", "fr"); err != nil {
		t.Fatalf("RequestLink: %v", err)
	}
	token := tokenFromURL(t, mailer.awaitSend(t).URL)

	member = false
	if _, err := svc.Consume(context.Background(), token); !errors.Is(err, ErrInvalidMagicLink) {
		t.Errorf("err = %v, attendu ErrInvalidMagicLink", err)
	}
}
