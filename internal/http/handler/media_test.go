package handler

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edecan/internal/auth"
	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/core/service"
	"edecan/internal/infra/attachment"
	gormrepo "edecan/internal/infra/persistence/gorm"
)

// slogDiscard tait les journaux du handler pendant les tests.
func slogDiscard() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newMediaTestHandlers monte des Handlers réduits à ce que sert la route
// média, sème une image d'outil et retourne sa référence.
func newMediaTestHandlers(t *testing.T) (*Handlers, model.MediaRef, model.SessionID) {
	t.Helper()

	db, err := gormrepo.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("ouverture base: %v", err)
	}

	store, err := attachment.NewLocalStore(filepath.Join(t.TempDir(), "media"))
	if err != nil {
		t.Fatalf("magasin: %v", err)
	}

	ctx := context.Background()
	sessions := gormrepo.NewSessionRepository(db)
	shares := gormrepo.NewShareRepository(db)
	messages := gormrepo.NewMessageRepository(db)
	media := gormrepo.NewChatMediaRepository(db)

	sess := &model.Session{ProjectID: "p", UserID: 1, Title: "Session", Status: model.SessionStatusActive, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := sessions.Save(ctx, sess); err != nil {
		t.Fatalf("session: %v", err)
	}

	mediaService := service.NewChatMediaService(media, store, sessions, shares)
	url, err := mediaService.StoreToolMedia(ctx, sess.ID, "fetch_image", "image/png", "Écran des commandes", []byte("des octets png"))
	if err != nil {
		t.Fatalf("stockage: %v", err)
	}

	h := &Handlers{
		ChatMediaService: mediaService,
		ShareService:     service.NewShareService(shares, sessions, messages),
		Logger:           slogDiscard(),
	}

	return h, model.MediaRef(strings.TrimPrefix(url, "/chat/media/")), sess.ID
}

func getMedia(t *testing.T, h *Handlers, ref model.MediaRef) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/chat/media/"+string(ref), nil)
	req.SetPathValue("ref", string(ref))
	rec := httptest.NewRecorder()

	h.ChatMediaHandler(rec, req)

	return rec
}

// Sans session ni partage, la référence ne doit rien livrer : c'est ce qui
// empêche de piocher dans les conversations d'autrui à partir d'une URL.
func TestChatMediaHandlerAnonymousRefusedWhenNotShared(t *testing.T) {
	h, ref, _ := newMediaTestHandlers(t)

	// SessionStore laissé nil : la requête ne porte aucune identité, elle est
	// donc traitée comme anonyme (cf. ChatMediaHandler).
	if rec := getMedia(t, h, ref); rec.Code != http.StatusNotFound {
		t.Fatalf("attendu 404, obtenu %d", rec.Code)
	}
}

// Le propriétaire de la session, lui, doit obtenir son image sans passer par
// un partage.
func TestChatMediaHandlerOwnerServed(t *testing.T) {
	h, ref, _ := newMediaTestHandlers(t)

	store := auth.NewCookieSessionStore([]byte("secret-de-test"), &stubUserRepository{user: &model.User{ID: 1, Email: "u@exemple.test"}}, false)
	h.SessionStore = store

	req := httptest.NewRequest(http.MethodGet, "/chat/media/"+string(ref), nil)
	req.SetPathValue("ref", string(ref))
	rec := httptest.NewRecorder()

	// Pose le cookie de session comme le ferait une connexion, puis rejoue la
	// requête avec.
	issued := httptest.NewRecorder()
	store.IssueSession(issued, model.UserID(1))
	for _, cookie := range issued.Result().Cookies() {
		req.AddCookie(cookie)
	}

	h.ChatMediaHandler(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("attendu 200, obtenu %d", rec.Code)
	}
	if g := rec.Body.String(); g != "des octets png" {
		t.Errorf("corps: attendu les octets stockés, obtenu %q", g)
	}
}

// stubUserRepository résout l'utilisateur porté par le cookie de session.
type stubUserRepository struct {
	port.UserRepository
	user *model.User
}

func (r *stubUserRepository) FindByID(ctx context.Context, id model.UserID) (*model.User, error) {
	if r.user != nil && r.user.ID == id {
		return r.user, nil
	}
	return nil, nil
}

// Le pendant : une conversation partagée doit livrer ses images, sinon la page
// publique les affiche cassées.
func TestChatMediaHandlerAnonymousServedWhenShared(t *testing.T) {
	h, ref, sessionID := newMediaTestHandlers(t)

	if _, err := h.ShareService.CreateOrGet(context.Background(), sessionID, 1); err != nil {
		t.Fatalf("partage: %v", err)
	}

	rec := getMedia(t, h, ref)
	if rec.Code != http.StatusOK {
		t.Fatalf("attendu 200, obtenu %d", rec.Code)
	}
	if e, g := "image/png", rec.Header().Get("Content-Type"); e != g {
		t.Errorf("Content-Type: attendu %q, obtenu %q", e, g)
	}
	if g := rec.Header().Get("X-Content-Type-Options"); g != "nosniff" {
		t.Errorf("X-Content-Type-Options: attendu nosniff, obtenu %q", g)
	}
	if g := rec.Body.String(); g != "des octets png" {
		t.Errorf("corps: attendu les octets stockés, obtenu %q", g)
	}
}

func TestChatMediaHandlerUnknownRefIsNotFound(t *testing.T) {
	h, _, _ := newMediaTestHandlers(t)

	if rec := getMedia(t, h, model.MediaRef("inexistant")); rec.Code != http.StatusNotFound {
		t.Fatalf("attendu 404, obtenu %d", rec.Code)
	}
}

// Sans magasin configuré, la route existe mais ne sert rien.
func TestChatMediaHandlerWithoutServiceIsNotFound(t *testing.T) {
	h := &Handlers{Logger: slogDiscard()}

	if rec := getMedia(t, h, model.MediaRef("peu-importe")); rec.Code != http.StatusNotFound {
		t.Fatalf("attendu 404, obtenu %d", rec.Code)
	}
}
