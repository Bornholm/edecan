package handler

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edecan/internal/auth"
	"edecan/internal/core/model"
	"edecan/internal/core/service"
	gormrepo "edecan/internal/infra/persistence/gorm"
)

func TestSessionTitleHandlers(t *testing.T) {
	db, err := gormrepo.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	sessions := gormrepo.NewSessionRepository(db)
	s := &model.Session{UserID: 1, ProjectID: "p", Title: "Ancien", Status: model.SessionStatusActive, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := sessions.Save(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	h := &Handlers{
		ChatService: service.NewChatService(sessions, gormrepo.NewMessageRepository(db), nil, nil, nil, nil, nil),
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	request := func(handle http.HandlerFunc, user model.UserID, title string) (int, string) {
		form := url.Values{"title": {title}}
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = r.WithContext(auth.WithIdentity(r.Context(), &model.User{ID: user}))
		r.SetPathValue("slug", "p")
		r.SetPathValue("sessionID", "1")
		w := httptest.NewRecorder()
		handle(w, r)
		return w.Code, w.Body.String()
	}

	// Le navigateur refuse un titre blanc avant l'envoi, le serveur aussi.
	if code, _ := request(h.RenameSession, 1, "  \t "); code != http.StatusUnprocessableEntity {
		t.Errorf("titre blanc : statut %d", code)
	}
	if code, _ := request(h.RenameSession, 2, "Volé"); code == http.StatusOK {
		t.Error("titre modifié par un autre utilisateur")
	}
	if code, body := request(h.RenameSessionForm, 1, ""); code != http.StatusOK || !strings.Contains(body, "data-edc-title-editor") || !strings.Contains(body, `value="Ancien"`) {
		t.Errorf("zone de saisie : statut %d, %s", code, body)
	}

	const (
		tab     = "<title>Nouveau · "
		rail    = `id="session-rail-title-1"`
		stopped = `<div id="session-auto-title" hx-swap-oob="delete">`
	)
	for _, tc := range []struct {
		name   string
		handle http.HandlerFunc
		// oob compte les remplacements hors cible : le titre en tête n'en est
		// un que s'il arrive sans avoir été demandé.
		oob int
	}{
		{"renommage", h.RenameSession, 2},
		{"titre automatique", h.AutoTitle, 3},
	} {
		code, body := request(tc.handle, 1, " Nouveau  ")
		if code != http.StatusOK || strings.Count(body, "hx-swap-oob") != tc.oob {
			t.Errorf("%s : statut %d, %d remplacements hors cible, attendu %d", tc.name, code, strings.Count(body, "hx-swap-oob"), tc.oob)
		}
		for _, part := range []string{tab, rail, stopped, `id="session-title"`} {
			if !strings.Contains(body, part) {
				t.Errorf("%s : %q absent de %s", tc.name, part, body)
			}
		}
	}
}
