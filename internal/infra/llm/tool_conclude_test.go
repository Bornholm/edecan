package llm

import (
	"context"
	"testing"
	"time"

	"github.com/bornholm/genai/llm"
)

// emptyThenAnswerClient renvoie une réponse textuelle vide tant que la consigne
// de conclusion n'a pas été injectée, puis une vraie réponse — le cas d'un
// modèle qui rend la main sans rien dire (budget de complétion consommé par le
// raisonnement, par exemple).
type emptyThenAnswerClient struct {
	completions    int
	sawInstruction bool
}

func (c *emptyThenAnswerClient) ChatCompletion(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	opts := &llm.ChatCompletionOptions{}
	for _, fn := range funcs {
		fn(opts)
	}
	c.completions++

	if len(opts.Messages) > 0 && opts.Messages[len(opts.Messages)-1].Content() == forceAnswerInstruction(ctx) {
		c.sawInstruction = true
		return stubResponse{content: "réponse après relance"}, nil
	}
	return stubResponse{content: "   "}, nil
}

func (c *emptyThenAnswerClient) ChatCompletionStream(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	panic("non utilisé")
}

func (c *emptyThenAnswerClient) Embeddings(ctx context.Context, inputs []string, funcs ...llm.EmbeddingsOptionFunc) (llm.EmbeddingsResponse, error) {
	panic("non utilisé")
}

func (c *emptyThenAnswerClient) Transcription(ctx context.Context, audio []byte, funcs ...llm.TranscriptionOptionFunc) (llm.TranscriptionResponse, error) {
	panic("non utilisé")
}

// TestStreamWithToolsRetriesOnEmptyReply : une réponse vide ne doit pas être
// livrée telle quelle au handler (qui l'afficherait comme « aucune réponse
// produite », sans trace ni recours) mais déclencher la consigne de conclusion.
func TestStreamWithToolsRetriesOnEmptyReply(t *testing.T) {
	client := &emptyThenAnswerClient{}
	agent := NewChatAgent(client)

	ch, err := agent.streamWithTools(context.Background(),
		[]llm.Message{llm.NewMessage(llm.RoleUser, "bonjour")},
		[]llm.Tool{stubTool("aucun résultat", nil)}, toolLoopLimits{maxCompletionTokens: 256, maxIterations: 3})
	if err != nil {
		t.Fatal(err)
	}

	content, gotErr := drainChunks(t, ch)

	if gotErr {
		t.Fatal("une réponse vide doit être relancée, pas remontée comme erreur")
	}
	if !client.sawInstruction {
		t.Fatal("la consigne de conclusion doit être injectée après une réponse vide")
	}
	if content != "réponse après relance" {
		t.Fatalf("réponse de relance attendue, obtenu %q", content)
	}
	// Une seule complétion vide, puis la conclusion : pas de boucle.
	if client.completions != 2 {
		t.Fatalf("attendu 2 complétions, obtenu %d", client.completions)
	}
}

// alwaysEmptyClient ne produit jamais de contenu, consigne de conclusion
// comprise.
type alwaysEmptyClient struct {
	completions int
}

func (c *alwaysEmptyClient) ChatCompletion(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	c.completions++
	return stubResponse{content: ""}, nil
}

func (c *alwaysEmptyClient) ChatCompletionStream(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	panic("non utilisé")
}

func (c *alwaysEmptyClient) Embeddings(ctx context.Context, inputs []string, funcs ...llm.EmbeddingsOptionFunc) (llm.EmbeddingsResponse, error) {
	panic("non utilisé")
}

func (c *alwaysEmptyClient) Transcription(ctx context.Context, audio []byte, funcs ...llm.TranscriptionOptionFunc) (llm.TranscriptionResponse, error) {
	panic("non utilisé")
}

// TestStreamWithToolsErrorsOnEmptyConclusion : si même la conclusion est vide,
// c'est un échec — il doit être signalé comme tel, pas passé pour une
// génération réussie sans contenu.
func TestStreamWithToolsErrorsOnEmptyConclusion(t *testing.T) {
	client := &alwaysEmptyClient{}
	agent := NewChatAgent(client)

	ch, err := agent.streamWithTools(context.Background(),
		[]llm.Message{llm.NewMessage(llm.RoleUser, "bonjour")},
		[]llm.Tool{stubTool("aucun résultat", nil)}, toolLoopLimits{maxCompletionTokens: 256, maxIterations: 3})
	if err != nil {
		t.Fatal(err)
	}

	content, gotErr := drainChunks(t, ch)

	if !gotErr {
		t.Fatal("une conclusion vide doit produire un fragment d'erreur")
	}
	if content != "" {
		t.Fatalf("aucun contenu attendu, obtenu %q", content)
	}
	// Une complétion de boucle (vide, qui la clôt) puis chaque variante de
	// conclusion, toutes vides : l'erreur n'est émise qu'après les avoir
	// épuisées.
	if want := 1 + len(conclusionAttempts(nil, nil, 0, "", nil)); client.completions != want {
		t.Fatalf("attendu %d complétions, obtenu %d", want, client.completions)
	}
}

// slowTool construit l'outil de test avec une durée d'exécution donnée, pour
// qu'une boucle d'outils consomme du temps de façon réaliste.
func slowTool(d time.Duration) llm.Tool {
	return llm.NewFuncTool(testToolName, "outil de test lent", map[string]any{},
		func(ctx context.Context, params map[string]any) (llm.ToolResult, error) {
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return llm.NewToolResult("aucun résultat"), nil
		})
}

// TestStreamWithToolsConcludesBeforeDeadline : quand le budget de génération
// touche à sa fin, la boucle d'outils doit être close au profit d'une réponse
// formulée à partir de ce qui a été collecté — plutôt que de se faire couper
// sèchement, perdant tout le travail des outils.
func TestStreamWithToolsConcludesBeforeDeadline(t *testing.T) {
	client := &stubClient{}
	agent := NewChatAgent(client)

	// Budget largement inférieur à concludeMargin : la marge retombe au quart
	// du budget, et la boucle doit conclure avant d'avoir épuisé son plafond
	// d'itérations (fixé très haut ici pour que seule la deadline puisse la
	// clore).
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	ch, err := agent.streamWithTools(ctx,
		[]llm.Message{llm.NewMessage(llm.RoleUser, "cherche longtemps")},
		[]llm.Tool{slowTool(20 * time.Millisecond)}, toolLoopLimits{maxCompletionTokens: 256, maxIterations: 1000})
	if err != nil {
		t.Fatal(err)
	}

	content, gotErr := drainChunks(t, ch)

	if gotErr {
		t.Fatal("l'approche de la deadline doit produire une conclusion, pas une erreur")
	}
	if !client.sawInstruction {
		t.Fatal("la consigne de conclusion doit être injectée à l'approche de la deadline")
	}
	if content != "réponse finale à partir du contexte" {
		t.Fatalf("réponse de conclusion attendue, obtenu %q", content)
	}
	if client.autoCalls >= 1000 {
		t.Fatal("la boucle ne devait pas atteindre son plafond d'itérations")
	}
}

// TestConclusionMarginWithoutDeadline : sans deadline, il n'y a pas de réserve
// à prendre — la boucle n'est bornée que par son plafond d'itérations.
func TestConclusionMarginWithoutDeadline(t *testing.T) {
	if margin := conclusionMargin(context.Background()); margin != 0 {
		t.Fatalf("marge nulle attendue sans deadline, obtenu %s", margin)
	}
	if deadlineWithin(context.Background(), 0) {
		t.Fatal("aucune deadline ne peut être proche sur un contexte qui n'en a pas")
	}
}
