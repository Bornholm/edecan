package handler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"edecan/internal/auth"
	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/core/service"
	gormrepo "edecan/internal/infra/persistence/gorm"
	"edecan/internal/registry"
)

// titlingAgent ne sait que proposer un titre.
type titlingAgent struct {
	port.ChatAgent
	title string
	err   error
	asked int
}

func (a *titlingAgent) SuggestTitle(context.Context, model.Agent, []model.Message) (string, error) {
	a.asked++
	return a.title, a.err
}

func TestSessionTitleHandlers(t *testing.T) {
	db, err := gormrepo.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	sessions := gormrepo.NewSessionRepository(db)
	messages := gormrepo.NewMessageRepository(db)
	const titled, untitled = "1", "2"
	for _, title := range []string{"Ancien", ""} {
		s := &model.Session{UserID: 1, ProjectID: "p", Title: title, Status: model.SessionStatusActive, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		if err := sessions.Save(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		for _, role := range []model.MessageRole{model.MessageRoleUser, model.MessageRoleAssistant} {
			if err := messages.Save(context.Background(), &model.Message{SessionID: s.ID, Role: role, Content: "Bonjour", CreatedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
	}
	agent := &titlingAgent{err: errors.New("indisponible")}
	rules := []model.MembershipRule{{Pattern: "*@example.test", Role: model.RoleUser}}
	projects := map[model.ProjectID]model.Project{
		"p":     {ID: "p", AgentID: "a", Membership: rules},
		"autre": {ID: "autre", AgentID: "a", Membership: rules},
		"fermé": {ID: "fermé", AgentID: "a"},
	}
	h := &Handlers{
		Registry: &registry.Registry{ProjectByID: projects},
		ChatService: service.NewChatService(sessions, messages,
			projects,
			map[model.AgentID]model.Agent{"a": {ID: "a"}},
			map[model.AgentID]port.ChatAgent{"a": agent}, nil, nil),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	slug := "p"
	request := func(handle http.HandlerFunc, session string, user model.UserID, title string) (int, string) {
		form := url.Values{"title": {title}}
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = r.WithContext(auth.WithIdentity(r.Context(), &model.User{ID: user, Email: "camille@example.test"}))
		r.SetPathValue("slug", slug)
		r.SetPathValue("sessionID", session)
		w := httptest.NewRecorder()
		handle(w, r)
		return w.Code, w.Body.String()
	}

	// Le navigateur refuse un titre blanc avant l'envoi, le serveur aussi.
	if code, _ := request(h.RenameSession, titled, 1, "  \t "); code != http.StatusUnprocessableEntity {
		t.Errorf("titre blanc : statut %d", code)
	}
	if code, _ := request(h.RenameSession, titled, 2, "Volé"); code == http.StatusOK {
		t.Error("titre modifié par un autre utilisateur")
	}
	if code, body := request(h.RenameSessionForm, titled, 1, ""); code != http.StatusOK || !strings.Contains(body, "data-edc-title-editor") || !strings.Contains(body, `value="Ancien"`) {
		t.Errorf("zone de saisie : statut %d, %s", code, body)
	}

	// L'adresse doit être celle du projet de la session, et l'utilisateur en être
	// membre.
	for other, want := range map[string]int{"autre": http.StatusNotFound, "fermé": http.StatusForbidden, "absent": http.StatusNotFound} {
		slug = other
		for name, handle := range map[string]http.HandlerFunc{"AutoTitle": h.AutoTitle, "RenameSession": h.RenameSession, "RenameSessionForm": h.RenameSessionForm, "SessionTitle": h.SessionTitle} {
			if code, _ := request(handle, titled, 1, "Autre"); code != want {
				t.Errorf("%s dans le projet %s : statut %d, attendu %d", name, other, code, want)
			}
		}
	}
	slug = "p"

	// Un échec de l'agent laisse la page telle quelle.
	if code, body := request(h.AutoTitle, untitled, 1, ""); code != http.StatusNoContent || body != "" {
		t.Errorf("agent indisponible : statut %d, %s", code, body)
	}
	agent.title, agent.err = "Nouveau", nil

	for _, tc := range []struct {
		name    string
		handle  http.HandlerFunc
		session string
		// oob compte les remplacements hors cible : le titre en tête n'en est
		// un que s'il arrive sans avoir été demandé.
		oob int
	}{
		{"renommage", h.RenameSession, titled, 2},
		{"titre automatique", h.AutoTitle, untitled, 3},
	} {
		code, body := request(tc.handle, tc.session, 1, " Nouveau  ")
		if code != http.StatusOK || strings.Count(body, "hx-swap-oob") != tc.oob {
			t.Errorf("%s : statut %d, %d remplacements hors cible, attendu %d", tc.name, code, strings.Count(body, "hx-swap-oob"), tc.oob)
		}
		for _, part := range []string{
			"<title>Nouveau · ",
			`id="session-title"`,
			`id="session-rail-title-` + tc.session + `"`,
			`<div id="session-auto-title" hidden hx-swap-oob="true">`,
		} {
			if !strings.Contains(body, part) {
				t.Errorf("%s : %q absent de %s", tc.name, part, body)
			}
		}
	}
	if agent.asked != 2 {
		t.Errorf("agent interrogé %d fois, attendu une par demande de titre automatique", agent.asked)
	}

	say := func(handle http.HandlerFunc, session, message, content string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"content": {content}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = r.WithContext(auth.WithIdentity(r.Context(), &model.User{ID: 1, Email: "camille@example.test"}))
		r.SetPathValue("slug", "p")
		r.SetPathValue("sessionID", session)
		r.SetPathValue("messageID", message)
		w := httptest.NewRecorder()
		handle(w, r)
		return w
	}
	// Envoyer un message fait relire la liste.
	if w := say(h.PostMessage, titled, "", "Suite"); w.Code != http.StatusOK || w.Header().Get("HX-Trigger") != "edc:activity" {
		t.Errorf("envoi : statut %d, HX-Trigger %q", w.Code, w.Header().Get("HX-Trigger"))
	}

	// Corriger la première question fait relire la liste et, si le titre était
	// celui de l'agent, revient à la question et en redemande un.
	for session, untitles := range map[string]bool{titled: false, untitled: true} {
		id, err := parseSessionID(session)
		if err != nil {
			t.Fatal(err)
		}
		all, err := messages.ListBySession(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		w := say(h.EditMessage, session, strconv.FormatUint(uint64(all[0].ID), 10), "Question corrigée")
		if w.Code != http.StatusOK || w.Header().Get("HX-Trigger") != "edc:activity" {
			t.Errorf("correction : statut %d, HX-Trigger %q", w.Code, w.Header().Get("HX-Trigger"))
		}
		body := w.Body.String()
		for _, part := range []string{"<title>Question corrigée · ", `hx-post="/projects/p/chat/` + session + `/title/auto"`} {
			if strings.Contains(body, part) != untitles {
				t.Errorf("session %s : présence de %q = %t, attendu %t", session, part, !untitles, untitles)
			}
		}
	}
}
