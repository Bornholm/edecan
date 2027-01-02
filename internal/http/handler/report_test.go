package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"edecan/internal/auth"
	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/core/service"
	gormrepo "edecan/internal/infra/persistence/gorm"
	"edecan/internal/registry"
)

// reportMailbox retient les courriels envoyés, et échoue pour les adresses de down.
type reportMailbox struct {
	mu   sync.Mutex
	sent []port.ReportMail
	down map[string]bool
}

func (m *reportMailbox) SendReport(_ context.Context, mail port.ReportMail) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down[mail.To] {
		return errors.New("serveur injoignable")
	}
	m.sent = append(m.sent, mail)
	return nil
}

func TestReportConversation(t *testing.T) {
	ctx := context.Background()
	db, err := gormrepo.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	users, sessions, messages := gormrepo.NewUserRepository(db), gormrepo.NewSessionRepository(db), gormrepo.NewMessageRepository(db)
	people := map[string]*model.User{}
	for _, name := range []string{"camille", "sacha", "admin", "lecteur"} {
		u := &model.User{OIDCSubject: name, IdPName: "test", Email: name + "@example.test", DisplayName: name}
		if name == "lecteur" {
			u.Email = "lecteur@interne.test"
		}
		if err := users.Save(ctx, u); err != nil {
			t.Fatal(err)
		}
		people[name] = u
	}
	sess := &model.Session{UserID: people["camille"].ID, ProjectID: "p", Title: "Export", Status: model.SessionStatusActive, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := sessions.Save(ctx, sess); err != nil {
		t.Fatal(err)
	}
	for i, m := range []model.Message{
		{Role: model.MessageRoleUser, Content: "Pourquoi ?"},
		{Role: model.MessageRoleAssistant, ToolCalls: []model.ToolCall{{ID: "1", Name: "chercher", Arguments: `{"q":"export"}`}, {ID: "2", Name: "chercher", Arguments: `{"q":`}}},
		{Role: model.MessageRoleTool, ToolCallID: "1", ToolName: "chercher", Content: "résultat interne"},
		{Role: model.MessageRoleAssistant, Content: "Parce que.", Reasoning: "réflexion"},
	} {
		m.SessionID, m.CreatedAt = sess.ID, time.Now().Add(time.Duration(i)*time.Millisecond)
		if err := messages.Save(ctx, &m); err != nil {
			t.Fatal(err)
		}
	}

	members := []model.MembershipRule{{Pattern: "*@example.test", Role: model.RoleUser}}
	projects := map[model.ProjectID]model.Project{
		"p":     {ID: "p", Name: "Application", AgentID: "a", Membership: members},
		"autre": {ID: "autre", Membership: members},
		"ferme": {ID: "ferme"},
	}
	agents := map[model.AgentID]model.Agent{"a": {ID: "a", Provider: "openai", Model: "m", SystemPrompt: "consigne secrète"}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mailbox := &reportMailbox{down: map[string]bool{}}
	chat := service.NewChatService(sessions, messages, projects, agents, nil, nil, nil)
	reportService := func(retention time.Duration) *service.ReportService {
		return service.NewReportService(gormrepo.NewReportRepository(db), sessions, chat, mailbox, projects, agents, auth.MatchesPattern,
			service.ReportOptions{
				Recipients: []string{"Admin@example.test", "liste@example.test"},
				Readers:    []string{"*@Interne.test"},
				Retention:  retention,
				BaseURL:    "https://edecan.test/",
			}, logger)
	}
	store := auth.NewCookieSessionStore([]byte("secret"), users, false)
	h := &Handlers{ChatService: chat, ReportService: reportService(time.Hour), SessionStore: store, Logger: logger,
		Registry: &registry.Registry{ProjectByID: projects}}

	slug := "p"
	submit := func(who, comment string) (int, string) {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"comment": {comment}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = r.WithContext(auth.WithIdentity(r.Context(), people[who]))
		r.SetPathValue("slug", slug)
		r.SetPathValue("sessionID", "1")
		w := httptest.NewRecorder()
		h.SubmitReport(w, r)
		return w.Code, w.Body.String()
	}
	stored := func() (n int64) {
		db.Table("conversation_reports").Count(&n)
		return n
	}

	if code, _ := submit("sacha", "Curieux"); code != http.StatusForbidden {
		t.Errorf("conversation d'autrui signalée : %d", code)
	}
	for other, want := range map[string]int{"autre": http.StatusNotFound, "ferme": http.StatusForbidden} {
		slug = other
		if code, _ := submit("camille", "Mauvais projet"); code != want {
			t.Errorf("signalement depuis le projet %q : %d, attendu %d", other, code, want)
		}
	}
	slug = "p"
	tooLong := strings.Repeat("é", model.MaxReportCommentLength+1)
	for _, comment := range []string{" \r\n ", tooLong, strings.Repeat("a", maxReportFormBytes)} {
		if code, body := submit("camille", comment); code != http.StatusOK || !strings.Contains(body, `role="alert"`) {
			t.Errorf("commentaire invalide accepté : %d", code)
		}
	}
	mailbox.down = map[string]bool{"Admin@example.test": true, "liste@example.test": true}
	if _, body := submit("camille", "Rien ne part"); !strings.Contains(body, `role="alert"`) || !strings.Contains(body, "Rien ne part") {
		t.Errorf("échec d'envoi tu ou commentaire perdu : %s", body)
	}
	if len(mailbox.sent) != 0 || stored() != 0 {
		t.Fatalf("%d courriels et %d signalements, attendu aucun", len(mailbox.sent), stored())
	}

	// Un destinataire joignable suffit. Les sauts de ligne CRLF ne comptent
	// qu'une fois.
	mailbox.down = map[string]bool{"liste@example.test": true}
	comment := strings.Repeat("a\r\n", model.MaxReportCommentLength/2-5) + "fin"
	if _, body := submit("camille", comment); strings.Contains(body, `role="alert"`) || strings.Contains(body, "<form") {
		t.Fatalf("signalement refusé : %s", body)
	}
	if len(mailbox.sent) != 1 || stored() != 1 {
		t.Fatalf("%d courriels et %d signalements, attendu un", len(mailbox.sent), stored())
	}
	mail := mailbox.sent[0]
	token, ok := strings.CutPrefix(mail.URL, "https://edecan.test/reports/")
	if !ok || mail.ReporterEmail != "camille@example.test" || mail.Project != "Application" || mail.Title != "Export" || !strings.HasSuffix(mail.Comment, "\nfin") {
		t.Fatalf("courriel = %+v", mail)
	}

	// La copie survit à la suppression de la conversation.
	if err := chat.DeleteSession(ctx, sess.ID, people["camille"].ID); err != nil {
		t.Fatal(err)
	}

	download := func(who, token, query string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/reports/x"+query, nil)
		r.SetPathValue("token", token)
		if who != "" {
			w := httptest.NewRecorder()
			store.IssueSession(w, people[who].ID)
			r.AddCookie(w.Result().Cookies()[0])
		}
		w := httptest.NewRecorder()
		h.DownloadReport(w, r)
		return w
	}
	for who, want := range map[string]int{"camille": 403, "sacha": 403, "admin": 200, "lecteur": 200, "": 303} {
		if got := download(who, token, "").Code; got != want {
			t.Errorf("téléchargement par %q : %d, attendu %d", who, got, want)
		}
	}
	if got := download("admin", "inconnu", "").Code; got != http.StatusNotFound {
		t.Errorf("jeton inconnu : %d", got)
	}
	if w := download("admin", token, "?confirm"); !strings.Contains(w.Body.String(), `href="/reports/`+token+`"`) {
		t.Errorf("page de téléchargement = %s", w.Body)
	}

	w := download("admin", token, "")
	if got := w.Header().Get("Content-Disposition"); got != `attachment; filename="conversation-1.json"` {
		t.Errorf("nom de fichier = %q", got)
	}
	if strings.Contains(w.Body.String(), "consigne secrète") {
		t.Error("consigne de l'agent exportée")
	}
	var export struct {
		Report   struct{ Comment string }
		Agent    struct{ Model string }
		Messages []struct {
			Role, Content, Reasoning string
			ToolCallID               string `json:"tool_call_id"`
			ToolCalls                []struct {
				Name      string
				Arguments any
			} `json:"tool_calls"`
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &export); err != nil {
		t.Fatal(err)
	}
	if export.Report.Comment != mail.Comment || export.Agent.Model != "m" || len(export.Messages) != 4 {
		t.Fatalf("export = %+v", export)
	}
	calls := export.Messages[1].ToolCalls
	if args, _ := calls[0].Arguments.(map[string]any); args["q"] != "export" || calls[1].Arguments != `{"q":` {
		t.Errorf("arguments d'outils = %+v", calls)
	}
	if m := export.Messages[2]; m.ToolCallID != "1" || m.Content != "résultat interne" {
		t.Errorf("résultat d'outil = %+v", m)
	}
	if export.Messages[3].Reasoning != "réflexion" {
		t.Errorf("raisonnement absent : %+v", export.Messages[3])
	}

	// Sans session : connexion, puis retour au signalement, une seule fois.
	w = download("", token, "")
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(w.Result().Cookies()[0])
	back := httptest.NewRecorder()
	if got := h.pathAfterLogin(back, r); w.Header().Get("Location") != "/login" || got != "/reports/"+token+"?confirm" {
		t.Errorf("après connexion : %q", got)
	}
	if c := back.Result().Cookies(); len(c) != 1 || c[0].MaxAge >= 0 {
		t.Errorf("cookie conservé : %v", c)
	}
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: reportCookieName, Value: "//autre.test/x"})
	if got := h.pathAfterLogin(httptest.NewRecorder(), r); !strings.HasPrefix(got, "/reports/%2F%2Fautre.test") {
		t.Errorf("redirection détournée : %q", got)
	}

	h.ReportService = reportService(time.Nanosecond)
	if got := download("admin", token, "").Code; got != http.StatusNotFound {
		t.Errorf("signalement expiré servi : %d", got)
	}

	// La purge épargne ce qui n'a pas expiré.
	running, cancel := context.WithCancel(ctx)
	defer cancel()
	reports := gormrepo.NewReportRepository(db)
	go service.PurgeReports(running, reports, time.Hour, logger)
	time.Sleep(50 * time.Millisecond)
	if got := stored(); got != 1 {
		t.Errorf("signalement purgé avant son terme : %d restant", got)
	}
	go service.PurgeReports(running, reports, time.Nanosecond, logger)
	for deadline := time.Now().Add(5 * time.Second); stored() != 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("signalement expiré conservé")
		}
	}
}
