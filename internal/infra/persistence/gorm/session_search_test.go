package gorm

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"edecan/internal/core/model"
	"edecan/internal/textsearch"
)

func TestSearchByUserAndProject(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sessions, messages := NewSessionRepository(db), NewMessageRepository(db)

	ref := model.TicketRef("42")
	now := time.Now()
	add := func(user model.UserID, project model.ProjectID, title string, ticket *model.TicketRef, msgs ...model.Message) model.SessionID {
		t.Helper()
		now = now.Add(time.Second)
		s := &model.Session{UserID: user, ProjectID: project, Title: title, ConvertedTicketRef: ticket, CreatedAt: now, UpdatedAt: now}
		if err := sessions.Save(ctx, s); err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			m.SessionID, m.CreatedAt = s.ID, now
			if err := messages.Save(ctx, &m); err != nil {
				t.Fatal(err)
			}
		}
		return s.ID
	}
	user := func(content string) model.Message {
		return model.Message{Role: model.MessageRoleUser, Content: content}
	}

	export := add(1, "p", "Export illisible", nil,
		user("Bonjour, où est l’export ?"),
		model.Message{Role: model.MessageRoleAssistant, Content: "L’export se trouve dans les Données de référence."})
	untitled := add(1, "p", "", &ref, user("Mes ACCENTS sont cassés"))
	add(1, "p", "Autre", nil,
		model.Message{Role: model.MessageRoleTool, ToolCallID: "c", Content: "secret-outil"},
		model.Message{Role: model.MessageRoleAssistant, Content: "secret-appel", ToolCalls: []model.ToolCall{{ID: "c", Name: "x"}}},
		model.Message{Role: model.MessageRoleSummary, Content: "secret-resume"})
	add(2, "p", "Export d'autrui", nil, user("accents"))
	add(1, "q", "Export d'un autre projet", nil, user("accents"))

	tests := []struct {
		query   string
		want    []model.SessionID
		message string
	}{
		{"EXPORT", []model.SessionID{export}, "Bonjour, où est l’export ?"},
		{"export donnees", []model.SessionID{export}, "L’export se trouve dans les Données de référence."},
		{"illisible reference", []model.SessionID{export}, "L’export se trouve dans les Données de référence."},
		{"accents", []model.SessionID{untitled}, "Mes ACCENTS sont cassés"},
		{"#42", []model.SessionID{untitled}, ""},
		{"42 casses", []model.SessionID{untitled}, "Mes ACCENTS sont cassés"},
		{"export absent", nil, ""},
		{"secret", nil, ""},
		{"%", nil, ""},
		{"' OR 1=1 --", nil, ""},
		{"", nil, ""},
	}
	for _, tc := range tests {
		got, err := sessions.SearchByUserAndProject(ctx, 1, "p", textsearch.Words(tc.query), 10)
		if err != nil {
			t.Fatalf("%q : %v", tc.query, err)
		}
		var ids []model.SessionID
		for _, m := range got {
			ids = append(ids, m.Session.ID)
		}
		if !slices.Equal(ids, tc.want) {
			t.Errorf("%q : sessions = %v, attendu %v", tc.query, ids, tc.want)
		} else if len(got) > 0 && got[0].Message != tc.message {
			t.Errorf("%q : message = %q, attendu %q", tc.query, got[0].Message, tc.message)
		}
	}

	got, err := sessions.SearchByUserAndProject(ctx, 1, "p", textsearch.Words("e"), 2)
	if err != nil || len(got) != 2 || got[0].Session.UpdatedAt.Before(got[1].Session.UpdatedAt) {
		t.Errorf("borne ou ordre non respecté : %+v, erreur = %v", got, err)
	}
	if got[1].Session.DisplayTitle() != "Mes ACCENTS sont cassés" {
		t.Errorf("session sans titre : %q", got[1].Session.DisplayTitle())
	}
}

// Un message très long n'est pas rapporté en entier.
func TestSearchReturnsPassage(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sessions, messages := NewSessionRepository(db), NewMessageRepository(db)
	s := &model.Session{UserID: 1, ProjectID: "p", UpdatedAt: time.Now()}
	if err := sessions.Save(ctx, s); err != nil {
		t.Fatal(err)
	}
	filler := strings.Repeat("é", 100_000)
	if err := messages.Save(ctx, &model.Message{SessionID: s.ID, Role: model.MessageRoleUser, Content: filler + "aiguille" + filler}); err != nil {
		t.Fatal(err)
	}
	got, err := sessions.SearchByUserAndProject(ctx, 1, "p", []string{"aiguille"}, 10)
	if err != nil || len(got) != 1 {
		t.Fatal(len(got), err)
	}
	if n := utf8.RuneCountInString(got[0].Message); n != 2*matchMargin || !strings.Contains(got[0].Message, "aiguille") {
		t.Errorf("passage de %d caractères", n)
	}
}

// Ordre de grandeur attendu : quelques dizaines de millisecondes pour un
// historique bien plus fourni que ceux observés.
func BenchmarkSearch(b *testing.B) {
	db, err := Open(filepath.Join(b.TempDir(), "test.db"))
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	sessions, messages := NewSessionRepository(db), NewMessageRepository(db)
	for i := range 200 {
		s := &model.Session{UserID: 1, ProjectID: "p", Title: "Conversation", UpdatedAt: time.Now()}
		if err := sessions.Save(ctx, s); err != nil {
			b.Fatal(err)
		}
		for range 10 {
			content := string(slices.Repeat([]byte("Une réponse détaillée avec des accents. "), 50))
			if i%20 == 0 {
				content += "aiguille"
			}
			if err := messages.Save(ctx, &model.Message{SessionID: s.ID, Role: model.MessageRoleAssistant, Content: content}); err != nil {
				b.Fatal(err)
			}
		}
	}
	for _, query := range []string{"aiguille", "aiguille une reponse detaillee avec des accents ."} {
		words := textsearch.Words(query)
		b.Run(strconv.Itoa(len(words)), func(b *testing.B) {
			for b.Loop() {
				if got, err := sessions.SearchByUserAndProject(ctx, 1, "p", words, 50); err != nil || len(got) != 10 {
					b.Fatal(len(got), err)
				}
			}
		})
	}
}
