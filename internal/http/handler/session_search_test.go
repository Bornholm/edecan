package handler

import (
	"context"
	"fmt"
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
	"edecan/internal/registry"
)

func TestSearchSessions(t *testing.T) {
	db, err := gormrepo.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sessions, messages := gormrepo.NewSessionRepository(db), gormrepo.NewMessageRepository(db)
	add := func(user model.UserID, title, content string) {
		t.Helper()
		s := &model.Session{UserID: user, ProjectID: "p", Title: title, Status: model.SessionStatusActive, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		if err := sessions.Save(ctx, s); err != nil {
			t.Fatal(err)
		}
		if err := messages.Save(ctx, &model.Message{SessionID: s.ID, Role: model.MessageRoleUser, Content: content, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	add(1, "Export illisible", "Les <accents> sont cassés")
	add(2, "Export d'autrui", "secret")
	for i := range service.MaxSearchResults {
		add(1, fmt.Sprintf("Série %d", i), "lot")
	}

	h := &Handlers{
		Registry: &registry.Registry{ProjectByID: map[model.ProjectID]model.Project{
			"p": {ID: "p", Membership: []model.MembershipRule{{Pattern: "*@example.test", Role: model.RoleUser}}},
		}},
		ChatService: service.NewChatService(sessions, messages, nil, nil, nil, nil, nil),
	}
	search := func(email, query string) (int, string, int) {
		r := httptest.NewRequest(http.MethodGet, "/projects/p/chat/sessions?q="+url.QueryEscape(query), nil)
		r = r.WithContext(auth.WithIdentity(ctx, &model.User{ID: 1, Email: email}))
		r.SetPathValue("slug", "p")
		w := httptest.NewRecorder()
		h.SearchSessions(w, r)
		return w.Code, w.Body.String(), strings.Count(w.Body.String(), `class="edc-session-item__link"`)
	}

	if code, body, _ := search("camille@ailleurs.test", "export"); code != http.StatusForbidden || strings.Contains(body, "Export") {
		t.Errorf("hors du projet : statut %d, %s", code, body)
	}

	const member = "camille@example.test"
	for _, tc := range []struct {
		query string
		items int
		want  string
	}{
		{"export", 1, "<mark>Export</mark> illisible"},
		{"ACCENTS", 1, "&lt;<mark>accents</mark>&gt;"},
		{"secret", 0, "Aucune conversation"},
		// Vide ou blanche, la recherche rend la liste entière.
		{"", service.MaxSearchResults + 1, "Export illisible"},
		{"  ", service.MaxSearchResults + 1, "Export illisible"},
		{"lot", service.MaxSearchResults, fmt.Sprintf("%d conversations trouvées", service.MaxSearchResults)},
		{"s", service.MaxSearchResults, fmt.Sprintf("Plus de %d conversations", service.MaxSearchResults)},
	} {
		code, body, items := search(member, tc.query)
		if code != http.StatusOK || items != tc.items || !strings.Contains(body, tc.want) {
			t.Errorf("%q : statut %d, %d résultats (attendu %d), %q attendu dans %.300s", tc.query, code, items, tc.items, tc.want, body)
		}
		if strings.Contains(body, "autrui") {
			t.Errorf("%q : la session d'un autre utilisateur est rendue", tc.query)
		}
	}
}
