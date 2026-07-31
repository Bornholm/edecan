package llm

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/bornholm/genai/llm"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

// recordingMediaStore capte les médias que l'agent lui confie.
type recordingMediaStore struct {
	sessions  []model.SessionID
	mimeTypes []string
	data      [][]byte
	err       error
}

func (s *recordingMediaStore) StoreToolMedia(ctx context.Context, sessionID model.SessionID, toolName string, mimeType string, alt string, data []byte) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	s.sessions = append(s.sessions, sessionID)
	s.mimeTypes = append(s.mimeTypes, mimeType)
	s.data = append(s.data, data)

	return "/chat/media/ref-de-test", nil
}

// imageToolMessage simule le retour d'un outil MCP servant une image (cf.
// genai/mcp/common, qui expose les contenus non textuels en pièces jointes).
func imageToolMessage(t *testing.T, payload []byte) llm.ToolMessage {
	t.Helper()

	attachment, err := llm.NewImageAttachment("image/png", base64.StdEncoding.EncodeToString(payload), false)
	if err != nil {
		t.Fatalf("pièce jointe: %v", err)
	}

	return llm.NewToolMessage(testToolCallID, llm.NewToolResult("Voici l'écran demandé.", attachment))
}

func mediaContext(sessionID string) context.Context {
	return port.WithMCPIdentity(context.Background(), port.MCPIdentity{SessionID: sessionID})
}

// L'image d'un outil doit devenir une URL que le modèle peut insérer dans sa
// réponse : sans cela il ne peut que parler d'une image qu'il ne montrera
// jamais.
func TestStoreToolMediaTurnsAttachmentIntoURL(t *testing.T) {
	payload := []byte("des octets png")
	store := &recordingMediaStore{}
	agent := NewChatAgent(&stubClient{}, WithToolMediaStore(store))

	tc := llm.NewToolCall(testToolCallID, testToolName, "{}")
	out := agent.storeToolMedia(mediaContext("42"), tc, imageToolMessage(t, payload))

	if len(store.data) != 1 {
		t.Fatalf("médias stockés: attendu 1, obtenu %d", len(store.data))
	}
	if e, g := model.SessionID(42), store.sessions[0]; e != g {
		t.Errorf("session: attendu %d, obtenu %d", e, g)
	}
	if e, g := "image/png", store.mimeTypes[0]; e != g {
		t.Errorf("type MIME: attendu %q, obtenu %q", e, g)
	}
	if g := string(store.data[0]); g != string(payload) {
		t.Errorf("contenu: attendu %q, obtenu %q", payload, g)
	}

	if !strings.Contains(out.Content(), "Voici l'écran demandé.") {
		t.Errorf("le texte d'origine doit être conservé, obtenu: %q", out.Content())
	}
	if !strings.Contains(out.Content(), "](/chat/media/ref-de-test)") {
		t.Errorf("le résultat doit porter le Markdown de l'image, obtenu: %q", out.Content())
	}

	// Les octets ne repartent pas vers le modèle : ils coûteraient cher pour
	// rien, le rôle « tool » ne les transportant pas chez la plupart des
	// fournisseurs.
	if len(out.Attachments()) != 0 {
		t.Errorf("pièces jointes: attendu aucune, obtenu %d", len(out.Attachments()))
	}
}

// Sans magasin configuré, le résultat traverse l'agent inchangé.
func TestStoreToolMediaWithoutStoreIsNoop(t *testing.T) {
	agent := NewChatAgent(&stubClient{})

	tc := llm.NewToolCall(testToolCallID, testToolName, "{}")
	in := imageToolMessage(t, []byte("des octets png"))
	out := agent.storeToolMedia(mediaContext("42"), tc, in)

	if len(out.Attachments()) != 1 {
		t.Errorf("le message doit être laissé tel quel, pièces jointes: %d", len(out.Attachments()))
	}
}

// Un média ne peut appartenir qu'à une session : sans identité dans le
// contexte, mieux vaut ne rien conserver que de le rattacher au hasard.
func TestStoreToolMediaWithoutSessionKeepsMessage(t *testing.T) {
	store := &recordingMediaStore{}
	agent := NewChatAgent(&stubClient{}, WithToolMediaStore(store))

	tc := llm.NewToolCall(testToolCallID, testToolName, "{}")
	out := agent.storeToolMedia(context.Background(), tc, imageToolMessage(t, []byte("des octets png")))

	if len(store.data) != 0 {
		t.Errorf("aucun média ne doit être stocké, obtenu %d", len(store.data))
	}
	if !strings.Contains(out.Content(), "Voici l'écran demandé.") {
		t.Errorf("le texte du résultat doit rester disponible, obtenu: %q", out.Content())
	}
}

// Un échec de stockage ne doit pas coûter la réponse : l'agent poursuit avec
// le texte du résultat.
func TestStoreToolMediaStorageFailureKeepsText(t *testing.T) {
	store := &recordingMediaStore{err: context.DeadlineExceeded}
	agent := NewChatAgent(&stubClient{}, WithToolMediaStore(store))

	tc := llm.NewToolCall(testToolCallID, testToolName, "{}")
	out := agent.storeToolMedia(mediaContext("42"), tc, imageToolMessage(t, []byte("des octets png")))

	if !strings.Contains(out.Content(), "Voici l'écran demandé.") {
		t.Errorf("le texte du résultat doit rester disponible, obtenu: %q", out.Content())
	}
	if strings.Contains(out.Content(), "/chat/media/") {
		t.Errorf("aucune URL ne doit être annoncée quand le stockage a échoué, obtenu: %q", out.Content())
	}
}

// Un résultat purement textuel ne doit rien déclencher.
func TestStoreToolMediaIgnoresTextOnlyResult(t *testing.T) {
	store := &recordingMediaStore{}
	agent := NewChatAgent(&stubClient{}, WithToolMediaStore(store))

	tc := llm.NewToolCall(testToolCallID, testToolName, "{}")
	in := llm.NewToolMessage(testToolCallID, llm.NewToolResult("trois résultats trouvés"))
	out := agent.storeToolMedia(mediaContext("42"), tc, in)

	if len(store.data) != 0 {
		t.Errorf("aucun média ne doit être stocké, obtenu %d", len(store.data))
	}
	if e, g := "trois résultats trouvés", out.Content(); e != g {
		t.Errorf("contenu: attendu %q, obtenu %q", e, g)
	}
}
