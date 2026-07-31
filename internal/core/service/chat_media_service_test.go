package service_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/core/service"
	"edecan/internal/infra/attachment"
	gormrepo "edecan/internal/infra/persistence/gorm"
)

// mediaFixture monte le service sur une base et un magasin temporaires, et
// sème une session appartenant à l'utilisateur 1.
func mediaFixture(t *testing.T) (*service.ChatMediaService, port.ShareRepository, model.SessionID) {
	t.Helper()

	db, err := gormrepo.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("ouverture base: %v", err)
	}

	store, err := attachment.NewLocalStore(filepath.Join(t.TempDir(), "media"))
	if err != nil {
		t.Fatalf("magasin: %v", err)
	}

	sessions := gormrepo.NewSessionRepository(db)
	shares := gormrepo.NewShareRepository(db)
	media := gormrepo.NewChatMediaRepository(db)

	sess := &model.Session{ProjectID: "p", UserID: 1, Title: "Session", Status: model.SessionStatusActive, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := sessions.Save(context.Background(), sess); err != nil {
		t.Fatalf("session: %v", err)
	}

	return service.NewChatMediaService(media, store, sessions, shares), shares, sess.ID
}

// storeTestMedia enregistre une image et retourne sa référence, extraite de
// l'URL retournée.
func storeTestMedia(t *testing.T, svc *service.ChatMediaService, sessionID model.SessionID) model.MediaRef {
	t.Helper()

	url, err := svc.StoreToolMedia(context.Background(), sessionID, "fetch_image", "image/png", "Écran des commandes", []byte("des octets png"))
	if err != nil {
		t.Fatalf("stockage: %v", err)
	}

	const prefix = "/chat/media/"
	if len(url) <= len(prefix) || url[:len(prefix)] != prefix {
		t.Fatalf("URL inattendue: %q", url)
	}

	return model.MediaRef(url[len(prefix):])
}

func TestChatMediaOwnerCanRead(t *testing.T) {
	svc, _, sessionID := mediaFixture(t)
	ref := storeTestMedia(t, svc, sessionID)

	content, mimeType, err := svc.Open(context.Background(), ref, &model.User{ID: 1})
	if err != nil {
		t.Fatalf("ouverture: %v", err)
	}
	defer content.Close()

	if e, g := "image/png", mimeType; e != g {
		t.Errorf("type MIME: attendu %q, obtenu %q", e, g)
	}

	data, _ := io.ReadAll(content)
	if !bytes.Equal([]byte("des octets png"), data) {
		t.Errorf("contenu: attendu les octets stockés, obtenu %q", data)
	}
}

// Le cloisonnement par utilisateur est la garantie centrale : un autre
// utilisateur authentifié ne doit rien pouvoir tirer d'une référence devinée.
func TestChatMediaOtherUserRefused(t *testing.T) {
	svc, _, sessionID := mediaFixture(t)
	ref := storeTestMedia(t, svc, sessionID)

	_, _, err := svc.Open(context.Background(), ref, &model.User{ID: 2})
	if !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("attendu ErrNotFound, obtenu %v", err)
	}
}

func TestChatMediaAnonymousRefusedWhenNotShared(t *testing.T) {
	svc, _, sessionID := mediaFixture(t)
	ref := storeTestMedia(t, svc, sessionID)

	_, _, err := svc.Open(context.Background(), ref, nil)
	if !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("attendu ErrNotFound, obtenu %v", err)
	}
}

// Une conversation partagée expose son texte : ses images doivent suivre,
// sans quoi la page publique afficherait des images cassées.
func TestChatMediaAnonymousAllowedWhenShared(t *testing.T) {
	svc, shares, sessionID := mediaFixture(t)
	ref := storeTestMedia(t, svc, sessionID)

	share := &model.SharedConversation{Token: "jeton-de-test", SessionID: sessionID, CreatedBy: 1, SharedAt: time.Now()}
	if err := shares.Save(context.Background(), share); err != nil {
		t.Fatalf("partage: %v", err)
	}

	content, _, err := svc.Open(context.Background(), ref, nil)
	if err != nil {
		t.Fatalf("ouverture: %v", err)
	}
	content.Close()
}

// La révocation du partage doit refermer l'accès aux images comme au texte.
func TestChatMediaAnonymousRefusedWhenShareRevoked(t *testing.T) {
	svc, shares, sessionID := mediaFixture(t)
	ref := storeTestMedia(t, svc, sessionID)

	revoked := time.Now()
	share := &model.SharedConversation{Token: "jeton-revoque", SessionID: sessionID, CreatedBy: 1, SharedAt: time.Now(), RevokedAt: &revoked}
	if err := shares.Save(context.Background(), share); err != nil {
		t.Fatalf("partage: %v", err)
	}

	_, _, err := svc.Open(context.Background(), ref, nil)
	if !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("attendu ErrNotFound, obtenu %v", err)
	}
}

func TestChatMediaUnknownRefIsNotFound(t *testing.T) {
	svc, _, _ := mediaFixture(t)

	_, _, err := svc.Open(context.Background(), model.MediaRef("inexistant"), &model.User{ID: 1})
	if !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("attendu ErrNotFound, obtenu %v", err)
	}
}
