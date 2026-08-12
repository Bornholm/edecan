package service_test

import (
	"context"
	"testing"

	"edecan/internal/core/model"
)

// TestLastAssistantReplyAfterCompletedGeneration : une génération aboutie clôt
// la conversation par la réponse de l'agent — un flux SSE qui se rouvre sur
// cette session n'a rien à régénérer.
func TestLastAssistantReplyAfterCompletedGeneration(t *testing.T) {
	svc, sessionID, _ := newChatService(t, 1)
	ctx := context.Background()

	toolTurns := []model.Message{
		{Role: model.MessageRoleAssistant, ToolCalls: []model.ToolCall{
			{ID: "call-1", Name: "search", Arguments: `{"q":"import fournisseur"}`},
		}},
		{Role: model.MessageRoleTool, ToolCallID: "call-1", ToolName: "search", Content: "procédure d'import"},
	}
	if err := svc.FinalizeReply(ctx, sessionID, "la commande part par courriel", "un raisonnement", toolTurns); err != nil {
		t.Fatalf("finalisation: %v", err)
	}

	reply, err := svc.LastAssistantReply(ctx, sessionID, 1)
	if err != nil {
		t.Fatalf("lecture: %v", err)
	}
	if reply == nil {
		t.Fatal("la réponse persistée doit être retournée, sans quoi la reconnexion relancerait la génération")
	}
	if reply.Content != "la commande part par courriel" || reply.Reasoning != "un raisonnement" {
		t.Fatalf("réponse mal restituée: %+v", reply)
	}
}

// TestLastAssistantReplyPendingGeneration : tant que le dernier message est
// celui de l'utilisateur, il reste une réponse à produire — une relance après
// échec ou après coupure ne doit pas être court-circuitée.
func TestLastAssistantReplyPendingGeneration(t *testing.T) {
	svc, sessionID, _ := newChatService(t, 1)
	ctx := context.Background()

	if _, err := svc.PostUserMessage(ctx, sessionID, 1, "comment se passe une commande ?"); err != nil {
		t.Fatalf("message utilisateur: %v", err)
	}

	reply, err := svc.LastAssistantReply(ctx, sessionID, 1)
	if err != nil {
		t.Fatalf("lecture: %v", err)
	}
	if reply != nil {
		t.Fatalf("aucune réponse ne doit être retournée tant qu'il en reste une à générer, obtenu %+v", reply)
	}
}

// TestLastAssistantReplyIsolatesUsers : le cloisonnement par utilisateur vaut
// ici comme partout — la réponse d'autrui n'est pas lisible.
func TestLastAssistantReplyIsolatesUsers(t *testing.T) {
	svc, sessionID, _ := newChatService(t, 1)
	ctx := context.Background()

	if err := svc.FinalizeReply(ctx, sessionID, "réponse privée", "", nil); err != nil {
		t.Fatalf("finalisation: %v", err)
	}

	if _, err := svc.LastAssistantReply(ctx, sessionID, 2); err == nil {
		t.Fatal("un autre utilisateur ne doit pas pouvoir lire la réponse de cette session")
	}
}
