package llm

import (
	"context"
	"strings"
	"testing"

	"github.com/bornholm/genai/llm"

	"edecan/internal/config"
)

// TestTruncateToolResultKeepsLimit : un résultat verbeux est coupé à la borne,
// et la coupe est annoncée au modèle — un extrait tronqué pris pour un extrait
// complet est précisément ce que le system prompt cherche à éviter.
func TestTruncateToolResultKeepsLimit(t *testing.T) {
	tc := llm.NewToolCall(testToolCallID, testToolName, "{}")
	long := strings.Repeat("a", 5000)
	toolMsg := llm.NewToolMessage(tc.ID(), llm.NewToolResult(long))

	got := truncateToolResult(context.Background(), tc, toolMsg, 1000)
	content := got.Content()

	if !strings.HasPrefix(content, strings.Repeat("a", 1000)) {
		t.Fatal("les premiers octets du résultat doivent être conservés tels quels")
	}
	if strings.Contains(content, strings.Repeat("a", 1001)) {
		t.Fatal("le résultat n'a pas été coupé à la borne")
	}
	if len(content) <= 1000 {
		t.Fatal("la mention de troncature doit être ajoutée au résultat coupé")
	}
	if !strings.Contains(content, "5000") {
		t.Fatalf("la mention doit indiquer la taille réelle du résultat: %q", content[1000:])
	}
}

// TestTruncateToolResultBelowLimit : en deçà de la borne, le message d'origine
// est retourné tel quel — aucune mention parasite dans le contexte.
func TestTruncateToolResultBelowLimit(t *testing.T) {
	tc := llm.NewToolCall(testToolCallID, testToolName, "{}")
	toolMsg := llm.NewToolMessage(tc.ID(), llm.NewToolResult("court"))

	if got := truncateToolResult(context.Background(), tc, toolMsg, 1000); got.Content() != "court" {
		t.Fatalf("résultat inchangé attendu, obtenu %q", got.Content())
	}
	// Borne désactivée : même un résultat énorme passe intact.
	long := llm.NewToolMessage(tc.ID(), llm.NewToolResult(strings.Repeat("a", 5000)))
	if got := truncateToolResult(context.Background(), tc, long, 0); len(got.Content()) != 5000 {
		t.Fatalf("aucune troncature attendue sans borne, obtenu %d octets", len(got.Content()))
	}
}

// TestTruncateToolResultCutsOnRuneBoundary : la coupe ne doit pas produire de
// chaîne UTF-8 invalide, que certains providers rejettent.
func TestTruncateToolResultCutsOnRuneBoundary(t *testing.T) {
	tc := llm.NewToolCall(testToolCallID, testToolName, "{}")
	// « é » fait 2 octets : une coupe à 5 octets tomberait au milieu du 3e.
	toolMsg := llm.NewToolMessage(tc.ID(), llm.NewToolResult(strings.Repeat("é", 100)))

	got := truncateToolResult(context.Background(), tc, toolMsg, 5)
	if !utf8ValidString(got.Content()) {
		t.Fatalf("chaîne invalide après troncature: %q", got.Content())
	}
}

func utf8ValidString(s string) bool {
	for _, r := range s {
		if r == '�' {
			return false
		}
	}
	return true
}

// TestTruncateToolResultKeepsAttachments : les pièces jointes ne pèsent pas sur
// le contexte (elles sont remplacées par des adresses en aval) — une troncature
// de texte ne doit donc pas les emporter.
func TestTruncateToolResultKeepsAttachments(t *testing.T) {
	tc := llm.NewToolCall(testToolCallID, testToolName, "{}")
	attachment, err := llm.NewImageAttachment("image/png", "ZGVzIG9jdGV0cw==", false)
	if err != nil {
		t.Fatalf("pièce jointe de test: %v", err)
	}
	toolMsg := llm.NewToolMessage(tc.ID(), llm.NewToolResult(strings.Repeat("a", 5000), attachment))

	got := truncateToolResult(context.Background(), tc, toolMsg, 100)
	if len(got.Attachments()) != 1 {
		t.Fatalf("pièce jointe perdue à la troncature: %d conservée(s)", len(got.Attachments()))
	}
}

// TestConclusionTokensFloor : la réponse finale ne descend jamais sous le
// plancher, même avec un agent configuré très bas — c'est là que le modèle doit
// impérativement écrire, sur un contexte gonflé par les outils.
func TestConclusionTokensFloor(t *testing.T) {
	if got := conclusionTokens(config.DefaultMaxCompletionTokens); got != minConclusionTokens {
		t.Fatalf("plancher attendu (%d), obtenu %d", minConclusionTokens, got)
	}
	if got := conclusionTokens(8192); got != 8192 {
		t.Fatalf("un plafond supérieur au plancher doit être conservé, obtenu %d", got)
	}
}

// budgetRecordingClient mémorise le budget de complétion demandé à chaque
// appel, pour vérifier celui de la conclusion.
type budgetRecordingClient struct {
	budgets []int
}

func (c *budgetRecordingClient) ChatCompletion(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	opts := &llm.ChatCompletionOptions{}
	for _, fn := range funcs {
		fn(opts)
	}
	if opts.MaxCompletionTokens != nil {
		c.budgets = append(c.budgets, *opts.MaxCompletionTokens)
	}
	if len(opts.Messages) > 0 && opts.Messages[len(opts.Messages)-1].Content() == forceAnswerInstruction(ctx) {
		return stubResponse{content: "conclusion"}, nil
	}
	return toolCallResponse(), nil
}

func (c *budgetRecordingClient) ChatCompletionStream(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	panic("non utilisé")
}

func (c *budgetRecordingClient) Embeddings(ctx context.Context, inputs []string, funcs ...llm.EmbeddingsOptionFunc) (llm.EmbeddingsResponse, error) {
	panic("non utilisé")
}

func (c *budgetRecordingClient) Transcription(ctx context.Context, audio []byte, funcs ...llm.TranscriptionOptionFunc) (llm.TranscriptionResponse, error) {
	panic("non utilisé")
}

// TestStreamWithToolsRaisesConclusionBudget : le plancher est bien appliqué à
// la complétion de conclusion, et à elle seule — les itérations d'outils
// gardent le plafond configuré.
func TestStreamWithToolsRaisesConclusionBudget(t *testing.T) {
	client := &budgetRecordingClient{}
	agent := NewChatAgent(client)

	ch, err := agent.streamWithTools(context.Background(),
		[]llm.Message{llm.NewMessage(llm.RoleUser, "cherche")},
		[]llm.Tool{stubTool("aucun résultat", nil)},
		toolLoopLimits{maxCompletionTokens: 256, maxIterations: 2})
	if err != nil {
		t.Fatal(err)
	}
	drainChunks(t, ch)

	if len(client.budgets) != 3 {
		t.Fatalf("attendu 3 complétions (2 itérations + conclusion), obtenu %d", len(client.budgets))
	}
	for i, budget := range client.budgets[:2] {
		if budget != 256 {
			t.Fatalf("itération %d: plafond configuré attendu (256), obtenu %d", i, budget)
		}
	}
	if last := client.budgets[2]; last != minConclusionTokens {
		t.Fatalf("conclusion: plancher attendu (%d), obtenu %d", minConclusionTokens, last)
	}
}
