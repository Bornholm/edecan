package service_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/core/service"
	"edecan/internal/infra/attachment"
	gormrepo "edecan/internal/infra/persistence/gorm"
)

// captureAgent enregistre l'historique qui lui est soumis, pour vérifier ce que
// le modèle reçoit réellement.
type captureAgent struct {
	history []model.Message
	// title est le titre proposé par l'agent ; titleHistory, ce qui lui a été
	// soumis pour le rédiger ; onSuggest, une action à mener pendant ce temps.
	title        string
	titleHistory []model.Message
	onSuggest    func()
}

func (a *captureAgent) StreamReply(ctx context.Context, agent model.Agent, history []model.Message) (<-chan port.ChatChunk, error) {
	a.history = history
	ch := make(chan port.ChatChunk)
	close(ch)
	return ch, nil
}

func (a *captureAgent) Summarize(context.Context, model.Agent, []model.Message) (string, error) {
	return "", nil
}

func (a *captureAgent) DraftTicket(context.Context, model.Agent, []model.Message, []model.TicketTemplate) (string, string, string, error) {
	return "", "", "", nil
}

func (a *captureAgent) SuggestTitle(_ context.Context, _ model.Agent, history []model.Message) (string, error) {
	a.titleHistory = history
	if a.onSuggest != nil {
		a.onSuggest()
	}
	return a.title, nil
}

func (a *captureAgent) ForgetSession(string) {}

// TestStreamAssistantReplyCarriesAttachmentData vérifie la chaîne complète :
// un fichier joint doit parvenir à l'agent avec son contenu chargé, sans quoi
// le modèle ne peut que constater son existence.
func TestStreamAssistantReplyCarriesAttachmentData(t *testing.T) {
	dir := t.TempDir()
	db, err := gormrepo.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("base: %v", err)
	}
	store, err := attachment.NewLocalStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("magasin: %v", err)
	}

	sessions := gormrepo.NewSessionRepository(db)
	sess := &model.Session{ProjectID: "p", UserID: 1, Status: model.SessionStatusActive, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := sessions.Save(context.Background(), sess); err != nil {
		t.Fatalf("session: %v", err)
	}

	agent := &captureAgent{}
	svc := service.NewChatService(
		sessions,
		gormrepo.NewMessageRepository(db),
		map[model.ProjectID]model.Project{"p": {ID: "p", AgentID: "a"}},
		map[model.AgentID]model.Agent{"a": {ID: "a"}},
		map[model.AgentID]port.ChatAgent{"a": agent},
		nil, nil,
		service.WithAttachments(gormrepo.NewMessageAttachmentRepository(db), store),
	)

	ctx := context.Background()
	if _, err := svc.PostUserMessage(ctx, sess.ID, 1, "regarde",
		service.NewAttachment{Filename: "capture.png", MimeType: "image/png", Content: strings.NewReader("\x89PNG-donnees")},
	); err != nil {
		t.Fatalf("envoi: %v", err)
	}

	if _, err := svc.StreamAssistantReply(ctx, sess.ID, &model.User{ID: 1}); err != nil {
		t.Fatalf("génération: %v", err)
	}

	if len(agent.history) != 1 {
		t.Fatalf("attendu 1 message soumis à l'agent, obtenu %d", len(agent.history))
	}
	atts := agent.history[0].Attachments
	if len(atts) != 1 {
		t.Fatalf("l'agent doit recevoir la pièce jointe, obtenu %d", len(atts))
	}
	if string(atts[0].Data) != "\x89PNG-donnees" {
		t.Fatalf("contenu non transmis à l'agent: %q", atts[0].Data)
	}
}
