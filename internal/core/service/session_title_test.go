package service_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/core/service"
	gormrepo "edecan/internal/infra/persistence/gorm"
)

func newTitleService(t *testing.T, agent *captureAgent) (*service.ChatService, model.SessionID) {
	t.Helper()
	db, err := gormrepo.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewChatService(
		gormrepo.NewSessionRepository(db),
		gormrepo.NewMessageRepository(db),
		map[model.ProjectID]model.Project{"p": {ID: "p", AgentID: "a"}},
		map[model.AgentID]model.Agent{"a": {ID: "a"}},
		map[model.AgentID]port.ChatAgent{"a": agent},
		nil, nil,
	)
	sess, err := svc.StartSession(context.Background(), "p", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	return svc, sess.ID
}

func say(t *testing.T, svc *service.ChatService, id model.SessionID, question, answer string) {
	t.Helper()
	ctx := context.Background()
	if _, err := svc.PostUserMessage(ctx, id, 1, question); err != nil {
		t.Fatal(err)
	}
	if answer == "" {
		return
	}
	turns := []model.Message{
		{Role: model.MessageRoleAssistant, ToolCalls: []model.ToolCall{{ID: "c", Name: "search"}}},
		{Role: model.MessageRoleTool, ToolCallID: "c", Content: "résultat d'outil"},
	}
	if err := svc.FinalizeReply(ctx, id, answer, "", turns); err != nil {
		t.Fatal(err)
	}
}

func onlySession(t *testing.T, svc *service.ChatService) *model.Session {
	t.Helper()
	list, err := svc.ListSessions(context.Background(), "p", 1)
	if err != nil || len(list) != 1 {
		t.Fatalf("liste = %v, erreur = %v", list, err)
	}
	return list[0]
}

func TestEnsureTitle(t *testing.T) {
	agent := &captureAgent{title: "  Export CSV\n illisible  "}
	svc, id := newTitleService(t, agent)
	ctx := context.Background()

	say(t, svc, id, "Mon export est illisible", "")
	if title, err := svc.EnsureTitle(ctx, id, 1); title != "" || err != nil {
		t.Fatalf("avant toute réponse : titre = %q, erreur = %v", title, err)
	}
	if got := onlySession(t, svc).DisplayTitle(); got != "Mon export est illisible" {
		t.Errorf("à défaut de titre, attendu la première question, obtenu %q", got)
	}

	if err := svc.FinalizeReply(ctx, id, strings.Repeat("é ", 5000), "", []model.Message{{Role: model.MessageRoleTool, Content: "outil"}}); err != nil {
		t.Fatal(err)
	}
	before := onlySession(t, svc).UpdatedAt
	title, err := svc.EnsureTitle(ctx, id, 1)
	if err != nil || title != "Export CSV illisible" {
		t.Fatalf("titre = %q, erreur = %v", title, err)
	}
	after := onlySession(t, svc)
	if after.Title != title || after.Excerpt != "" {
		t.Errorf("session relue : %+v", after)
	}
	if !after.UpdatedAt.Equal(before) {
		t.Error("titrer ne doit pas modifier la date d'activité")
	}
	if len(agent.titleHistory) != 2 {
		t.Fatalf("échanges soumis = %d, attendu 2 (sans tour d'outil)", len(agent.titleHistory))
	}
	if n := len([]rune(agent.titleHistory[1].Content)); n > 1500 {
		t.Errorf("réponse transmise en entier : %d caractères", n)
	}

	agent.title = "Un autre titre"
	if again, _ := svc.EnsureTitle(ctx, id, 1); again != title {
		t.Errorf("titre remplacé par %q", again)
	}
	if _, err := svc.EnsureTitle(ctx, id, 2); !errors.Is(err, service.ErrForbidden) {
		t.Errorf("session d'autrui : erreur = %v", err)
	}
}

// Un titre saisi pendant que l'agent rédige le sien doit l'emporter.
func TestEnsureTitleKeepsConcurrentRename(t *testing.T) {
	agent := &captureAgent{title: "Titre de l'agent"}
	svc, id := newTitleService(t, agent)
	say(t, svc, id, "Question", "Réponse")
	agent.onSuggest = func() {
		if _, err := svc.RenameSession(context.Background(), id, 1, "Mon titre"); err != nil {
			t.Fatal(err)
		}
	}
	if title, err := svc.EnsureTitle(context.Background(), id, 1); err != nil || title != "Mon titre" {
		t.Fatalf("titre = %q, erreur = %v", title, err)
	}
}

// Les premières générations peuvent échouer : la première réponse est tout de
// même transmise au modèle, avec la question à laquelle elle répond.
func TestEnsureTitleAfterFailedReplies(t *testing.T) {
	agent := &captureAgent{title: "Titre"}
	svc, id := newTitleService(t, agent)
	for range 5 {
		say(t, svc, id, "Toujours rien ?", "")
	}
	say(t, svc, id, "Et maintenant ?", "Réponse")
	say(t, svc, id, "Merci", "De rien")
	if title, err := svc.EnsureTitle(context.Background(), id, 1); err != nil || title != "Titre" {
		t.Fatalf("titre = %q, erreur = %v", title, err)
	}
	var got []string
	for _, m := range agent.titleHistory {
		got = append(got, m.Content)
	}
	if want := []string{"Toujours rien ?", "Toujours rien ?", "Et maintenant ?", "Réponse"}; !slices.Equal(got, want) {
		t.Errorf("échanges soumis = %q, attendu %q", got, want)
	}
}

func TestEnsureTitleAsksOnce(t *testing.T) {
	agent := &captureAgent{title: "Titre"}
	svc, id := newTitleService(t, agent)
	say(t, svc, id, "Question", "Réponse")

	calls := 0 // protégé par l'unicité que ce test vérifie (go test -race)
	second := make(chan string)
	agent.onSuggest = func() {
		calls++
		if calls > 1 {
			return
		}
		go func() {
			title, _ := svc.EnsureTitle(context.Background(), id, 1)
			second <- title
		}()
		time.Sleep(50 * time.Millisecond)
	}
	if title, err := svc.EnsureTitle(context.Background(), id, 1); err != nil || title != "Titre" {
		t.Fatalf("titre = %q, erreur = %v", title, err)
	}
	if title := <-second; title != "Titre" || calls != 1 {
		t.Errorf("second appel : titre = %q, %d générations", title, calls)
	}
}

func TestSessionTitleSeparatesExcerpt(t *testing.T) {
	svc, id := newTitleService(t, &captureAgent{})
	ctx := context.Background()
	say(t, svc, id, "Ma question", "")
	if title, excerpt, err := svc.SessionTitle(ctx, id, 1); title != "" || excerpt != "Ma question" || err != nil {
		t.Errorf("sans titre : %q, %q, %v", title, excerpt, err)
	}
	if _, err := svc.RenameSession(ctx, id, 1, "Mon titre"); err != nil {
		t.Fatal(err)
	}
	if title, excerpt, err := svc.SessionTitle(ctx, id, 1); title != "Mon titre" || excerpt != "" || err != nil {
		t.Errorf("avec titre : %q, %q, %v", title, excerpt, err)
	}
}

func TestRenameSession(t *testing.T) {
	svc, id := newTitleService(t, &captureAgent{})
	ctx := context.Background()

	if _, err := svc.RenameSession(ctx, id, 1, " \n "); !errors.Is(err, service.ErrEmptyTitle) {
		t.Errorf("titre vide : erreur = %v", err)
	}
	if _, err := svc.RenameSession(ctx, id, 2, "Vol"); !errors.Is(err, service.ErrNotFound) {
		t.Errorf("session d'autrui : erreur = %v", err)
	}
	title, err := svc.RenameSession(ctx, id, 1, strings.Repeat("mot ", 100))
	if err != nil || len([]rune(title)) > model.MaxSessionTitleLength || !strings.HasSuffix(title, "mot…") {
		t.Errorf("titre = %q, erreur = %v", title, err)
	}
}

// Enregistrer une session relue avant un renommage (envoi d'un message, fin de
// réponse) ne doit pas rétablir l'ancien titre.
func TestSaveKeepsTitle(t *testing.T) {
	db, err := gormrepo.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	repo, ctx := gormrepo.NewSessionRepository(db), context.Background()
	sess := &model.Session{ProjectID: "p", UserID: 1, Title: "Initial", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := repo.Save(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.SetTitle(ctx, sess.ID, 1, "Nouveau", false); !ok || err != nil {
		t.Fatal(ok, err)
	}
	sess.UpdatedAt = time.Now()
	if err := repo.Save(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.FindByID(ctx, sess.ID); got.Title != "Nouveau" {
		t.Errorf("titre = %q", got.Title)
	}
}

// Corriger la première question retire le titre qui portait sur l'ancienne,
// sauf s'il a été saisi. Corriger une question suivante le laisse en place.
func TestEditUserMessageDropsStaleTitle(t *testing.T) {
	ctx := context.Background()
	edit := func(t *testing.T, svc *service.ChatService, id model.SessionID, n int) {
		t.Helper()
		all, err := svc.ListMessages(ctx, id, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range all {
			if m.Role == model.MessageRoleUser {
				if n == 0 {
					if _, err := svc.EditUserMessage(ctx, id, 1, m.ID, "Question corrigée"); err != nil {
						t.Fatal(err)
					}
					return
				}
				n--
			}
		}
		t.Fatal("message introuvable")
	}

	agent := &captureAgent{title: "Titre rédigé"}
	svc, id := newTitleService(t, agent)
	say(t, svc, id, "Première question", "Réponse")
	if _, err := svc.EnsureTitle(ctx, id, 1); err != nil {
		t.Fatal(err)
	}
	say(t, svc, id, "Deuxième question", "Réponse")

	edit(t, svc, id, 1)
	if got := onlySession(t, svc).Title; got != "Titre rédigé" {
		t.Errorf("deuxième question corrigée : titre = %q", got)
	}
	edit(t, svc, id, 0)
	if got := onlySession(t, svc); got.Title != "" || got.DisplayTitle() != "Question corrigée" {
		t.Errorf("première question corrigée : titre = %q, affiché %q", got.Title, got.DisplayTitle())
	}

	if _, err := svc.RenameSession(ctx, id, 1, "Titre saisi"); err != nil {
		t.Fatal(err)
	}
	edit(t, svc, id, 0)
	if got := onlySession(t, svc).Title; got != "Titre saisi" {
		t.Errorf("titre saisi remplacé par %q", got)
	}
}

// Un titre dont la rédaction s'achève après la correction de la question porte
// sur l'ancienne : il est écarté, et un autre rédigé si l'agent a déjà répondu à
// la nouvelle.
func TestEnsureTitleDiscardsStaleSuggestion(t *testing.T) {
	for name, tc := range map[string]struct {
		answer, want string
	}{
		"sans réponse":    {"", ""},
		"réponse déjà là": {"Autre réponse", "Nouveau sujet"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			agent := &captureAgent{title: "Ancien sujet"}
			svc, id := newTitleService(t, agent)
			say(t, svc, id, "Ancienne question", "Réponse")
			all, err := svc.ListMessages(ctx, id, 1)
			if err != nil {
				t.Fatal(err)
			}
			edited := false
			agent.onSuggest = func() {
				if edited {
					agent.title = "Nouveau sujet"
					return
				}
				edited = true
				if _, err := svc.EditUserMessage(ctx, id, 1, all[0].ID, "Nouvelle question"); err != nil {
					t.Error(err)
				}
				if tc.answer != "" {
					if err := svc.FinalizeReply(ctx, id, tc.answer, "", nil); err != nil {
						t.Error(err)
					}
				}
			}
			if title, err := svc.EnsureTitle(ctx, id, 1); title != tc.want || err != nil {
				t.Errorf("titre = %q, erreur = %v", title, err)
			}
			if got := onlySession(t, svc).Title; got != tc.want {
				t.Errorf("titre enregistré = %q", got)
			}
		})
	}
}
