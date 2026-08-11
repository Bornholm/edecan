package service_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/service"
	gormrepo "edecan/internal/infra/persistence/gorm"
)

// newChatService monte un ChatService adossé à une base SQLite temporaire et y
// sème deux sessions appartenant à ownerID — la seconde sert aux cas de
// cloisonnement, où l'on vérifie qu'une ressource d'une session ne peut pas être
// atteinte depuis une autre. Aucun projet ni agent n'est déclaré : les cas
// testés ici ne sollicitent pas le LLM (StartSession, qui exige un projet
// déclaré, n'est donc pas utilisable pour semer ces sessions).
func newChatService(t *testing.T, ownerID model.UserID) (*service.ChatService, model.SessionID, model.SessionID) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := gormrepo.Open(dbPath)
	if err != nil {
		t.Fatalf("ouverture base de test: %v", err)
	}
	sessions := gormrepo.NewSessionRepository(db)
	msgs := gormrepo.NewMessageRepository(db)
	flags := gormrepo.NewRelevanceFlagRepository(db)

	seed := func(title string) model.SessionID {
		sess := &model.Session{
			ProjectID: "projet-test",
			UserID:    ownerID,
			Title:     title,
			Status:    model.SessionStatusActive,
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
		}
		if err := sessions.Save(context.Background(), sess); err != nil {
			t.Fatalf("création session: %v", err)
		}
		return sess.ID
	}

	svc := service.NewChatService(sessions, msgs, flags, nil, nil, nil, nil, nil)
	return svc, seed("Ma session"), seed("Une autre session")
}

// TestFinalizeReplyPersistsToolTurns : les allers-retours d'outils résolus
// pendant la génération doivent être enregistrés avant la réponse et dans leur
// ordre d'apparition — c'est cet historique qui permet à l'agent de retrouver,
// au tour suivant, ce que sa recherche a retourné.
func TestFinalizeReplyPersistsToolTurns(t *testing.T) {
	svc, sessionID, _ := newChatService(t, 1)
	ctx := context.Background()

	toolTurns := []model.Message{
		{Role: model.MessageRoleAssistant, ToolCalls: []model.ToolCall{
			{ID: "call-1", Name: "search", Arguments: `{"q":"code postal"}`},
		}},
		{Role: model.MessageRoleTool, ToolCallID: "call-1", ToolName: "search", Content: "extrait de ProfileType.php"},
	}

	if err := svc.FinalizeReply(ctx, sessionID, "le champ est conditionnel", "", toolTurns); err != nil {
		t.Fatalf("finalisation: %v", err)
	}

	messages, err := svc.ListMessages(ctx, sessionID, 1)
	if err != nil {
		t.Fatalf("relecture: %v", err)
	}
	if len(messages) != 3 {
		t.Fatalf("attendu 3 messages persistés (appels, résultat, réponse), obtenu %d", len(messages))
	}

	calls := messages[0]
	if len(calls.ToolCalls) != 1 {
		t.Fatalf("appels d'outils non restitués: %+v", calls)
	}
	if calls.ToolCalls[0].ID != "call-1" || calls.ToolCalls[0].Arguments != `{"q":"code postal"}` {
		t.Fatalf("appel mal restitué: %+v", calls.ToolCalls[0])
	}
	if calls.SessionID != sessionID {
		t.Fatalf("le tour d'outil doit être rattaché à la session %d, obtenu %d", sessionID, calls.SessionID)
	}

	result := messages[1]
	if result.Role != model.MessageRoleTool || result.ToolCallID != "call-1" {
		t.Fatalf("résultat d'outil mal restitué: %+v", result)
	}
	if result.Content != "extrait de ProfileType.php" {
		t.Fatalf("contenu du résultat attendu, obtenu %q", result.Content)
	}

	reply := messages[2]
	if reply.Role != model.MessageRoleAssistant || reply.Content != "le champ est conditionnel" {
		t.Fatalf("réponse finale attendue en dernier, obtenu %+v", reply)
	}
	if reply.IsToolTurn() {
		t.Fatal("la réponse finale ne doit pas être vue comme un tour d'outil")
	}
}

// TestFinalizeReplyWithoutToolTurns : sans outil mobilisé, seule la réponse est
// persistée (comportement historique inchangé).
func TestFinalizeReplyWithoutToolTurns(t *testing.T) {
	svc, sessionID, _ := newChatService(t, 1)
	ctx := context.Background()

	if err := svc.FinalizeReply(ctx, sessionID, "bonjour", "un raisonnement", nil); err != nil {
		t.Fatalf("finalisation: %v", err)
	}

	messages, err := svc.ListMessages(ctx, sessionID, 1)
	if err != nil {
		t.Fatalf("relecture: %v", err)
	}
	if len(messages) != 1 {
		t.Fatalf("attendu 1 message, obtenu %d", len(messages))
	}
	if messages[0].Reasoning != "un raisonnement" {
		t.Fatalf("raisonnement attendu, obtenu %q", messages[0].Reasoning)
	}
	if len(messages[0].ToolCalls) != 0 {
		t.Fatalf("aucun appel d'outil attendu, obtenu %d", len(messages[0].ToolCalls))
	}
}

// TestEditUserMessageRewindsConversation : rééditer un message doit réécrire
// son contenu ET supprimer tout ce qui le suivait — sans quoi la génération
// relancée repartirait d'un historique répondant à la version précédente.
func TestEditUserMessageRewindsConversation(t *testing.T) {
	svc, sessionID, _ := newChatService(t, 1)
	ctx := context.Background()

	first, err := svc.PostUserMessage(ctx, sessionID, 1, "quel est le code postal ?")
	if err != nil {
		t.Fatalf("premier message: %v", err)
	}
	// Une réponse assortie de son tour d'outil, puis un second échange : tout
	// cela doit disparaître au rembobinage.
	toolTurns := []model.Message{
		{Role: model.MessageRoleAssistant, ToolCalls: []model.ToolCall{{ID: "call-1", Name: "search"}}},
		{Role: model.MessageRoleTool, ToolCallID: "call-1", ToolName: "search", Content: "extrait"},
	}
	if err := svc.FinalizeReply(ctx, sessionID, "c'est 44000", "", toolTurns); err != nil {
		t.Fatalf("première réponse: %v", err)
	}
	if _, err := svc.PostUserMessage(ctx, sessionID, 1, "merci"); err != nil {
		t.Fatalf("second message: %v", err)
	}

	edited, err := svc.EditUserMessage(ctx, sessionID, 1, first.ID, "quel est le numéro de département ?")
	if err != nil {
		t.Fatalf("réédition: %v", err)
	}
	if edited.ID != first.ID {
		t.Fatalf("la réédition doit conserver le message %d, obtenu %d", first.ID, edited.ID)
	}

	messages, err := svc.ListMessages(ctx, sessionID, 1)
	if err != nil {
		t.Fatalf("relecture: %v", err)
	}
	if len(messages) != 1 {
		t.Fatalf("attendu le seul message rééedité, obtenu %d messages", len(messages))
	}
	if messages[0].Content != "quel est le numéro de département ?" {
		t.Fatalf("contenu non réécrit: %q", messages[0].Content)
	}
	if messages[0].Role != model.MessageRoleUser {
		t.Fatalf("rôle altéré: %q", messages[0].Role)
	}
}

// TestEditUserMessageKeepsEarlierMessages : le rembobinage s'arrête au message
// édité — ce qui le précède est le contexte de la correction, il doit survivre.
func TestEditUserMessageKeepsEarlierMessages(t *testing.T) {
	svc, sessionID, _ := newChatService(t, 1)
	ctx := context.Background()

	if _, err := svc.PostUserMessage(ctx, sessionID, 1, "bonjour"); err != nil {
		t.Fatalf("premier message: %v", err)
	}
	if err := svc.FinalizeReply(ctx, sessionID, "bonjour, que puis-je faire ?", "", nil); err != nil {
		t.Fatalf("première réponse: %v", err)
	}
	second, err := svc.PostUserMessage(ctx, sessionID, 1, "une queston")
	if err != nil {
		t.Fatalf("second message: %v", err)
	}
	if err := svc.FinalizeReply(ctx, sessionID, "je vous écoute", "", nil); err != nil {
		t.Fatalf("seconde réponse: %v", err)
	}

	if _, err := svc.EditUserMessage(ctx, sessionID, 1, second.ID, "une question"); err != nil {
		t.Fatalf("réédition: %v", err)
	}

	messages, err := svc.ListMessages(ctx, sessionID, 1)
	if err != nil {
		t.Fatalf("relecture: %v", err)
	}
	if len(messages) != 3 {
		t.Fatalf("attendu 3 messages conservés, obtenu %d", len(messages))
	}
	if messages[2].Content != "une question" {
		t.Fatalf("dernier message attendu rééedité, obtenu %q", messages[2].Content)
	}
}

// TestEditUserMessageRejectsForeignSession : un identifiant de message
// appartenant à une autre session ne doit rien laisser transparaître, ni
// permettre de tronquer la session visée.
func TestEditUserMessageRejectsForeignSession(t *testing.T) {
	svc, sessionID, otherID := newChatService(t, 1)
	ctx := context.Background()

	foreign, err := svc.PostUserMessage(ctx, otherID, 1, "message d'ailleurs")
	if err != nil {
		t.Fatalf("message de la seconde session: %v", err)
	}

	if _, err := svc.EditUserMessage(ctx, sessionID, 1, foreign.ID, "détourné"); !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("attendu ErrNotFound, obtenu %v", err)
	}
}

// TestEditUserMessageRejectsAssistantMessage : seul un message de l'utilisateur
// est rééditable — réécrire une réponse de l'agent falsifierait la conversation.
func TestEditUserMessageRejectsAssistantMessage(t *testing.T) {
	svc, sessionID, _ := newChatService(t, 1)
	ctx := context.Background()

	if err := svc.FinalizeReply(ctx, sessionID, "une réponse", "", nil); err != nil {
		t.Fatalf("réponse: %v", err)
	}
	messages, err := svc.ListMessages(ctx, sessionID, 1)
	if err != nil {
		t.Fatalf("relecture: %v", err)
	}

	if _, err := svc.EditUserMessage(ctx, sessionID, 1, messages[0].ID, "falsifié"); !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("attendu ErrNotFound, obtenu %v", err)
	}
}

// TestEditUserMessageRejectsOtherUser : le cloisonnement par session doit être
// vérifié avant toute modification.
func TestEditUserMessageRejectsOtherUser(t *testing.T) {
	svc, sessionID, _ := newChatService(t, 1)
	ctx := context.Background()

	msg, err := svc.PostUserMessage(ctx, sessionID, 1, "mon message")
	if err != nil {
		t.Fatalf("message: %v", err)
	}

	if _, err := svc.EditUserMessage(ctx, sessionID, 2, msg.ID, "intrusion"); !errors.Is(err, service.ErrForbidden) {
		t.Fatalf("attendu ErrForbidden, obtenu %v", err)
	}
	messages, err := svc.ListMessages(ctx, sessionID, 1)
	if err != nil {
		t.Fatalf("relecture: %v", err)
	}
	if len(messages) != 1 || messages[0].Content != "mon message" {
		t.Fatalf("le message ne doit pas avoir été touché: %+v", messages)
	}
}
