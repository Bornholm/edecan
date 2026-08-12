package llm

import (
	"context"
	"testing"

	"github.com/bornholm/genai/llm"

	"edecan/internal/core/model"
)

// extraFieldsRecordingClient mémorise les ExtraFields vus par chaque appel de
// complétion, streamé ou non — c'est le seul endroit où l'on peut vérifier
// qu'un champ configuré atteint réellement la requête, le corps JSON étant
// construit par le provider genai.
type extraFieldsRecordingClient struct {
	seen []map[string]any
}

func (c *extraFieldsRecordingClient) record(funcs []llm.ChatCompletionOptionFunc) {
	opts := &llm.ChatCompletionOptions{}
	for _, fn := range funcs {
		fn(opts)
	}
	c.seen = append(c.seen, opts.ExtraFields)
}

func (c *extraFieldsRecordingClient) ChatCompletion(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	c.record(funcs)
	return stubResponse{content: "réponse"}, nil
}

func (c *extraFieldsRecordingClient) ChatCompletionStream(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	c.record(funcs)
	out := make(chan llm.StreamChunk, 1)
	out <- llm.NewStreamChunk(llm.NewStreamDelta(llm.RoleAssistant, "réponse"))
	close(out)
	return out, nil
}

func (c *extraFieldsRecordingClient) Embeddings(ctx context.Context, inputs []string, funcs ...llm.EmbeddingsOptionFunc) (llm.EmbeddingsResponse, error) {
	panic("non utilisé")
}

func (c *extraFieldsRecordingClient) Transcription(ctx context.Context, audio []byte, funcs ...llm.TranscriptionOptionFunc) (llm.TranscriptionResponse, error) {
	panic("non utilisé")
}

// assertExtraFields vérifie que chaque complétion enregistrée porte le champ
// attendu : un paramètre de routage (le `plugins` de l'auto-router d'OpenRouter,
// par exemple) qui ne vaudrait que pour une partie des requêtes laisserait les
// autres partir sur le routage par défaut, sans que rien ne le signale.
func assertExtraFields(t *testing.T, client *extraFieldsRecordingClient, wantCalls int) {
	t.Helper()
	if len(client.seen) != wantCalls {
		t.Fatalf("attendu %d complétions, obtenu %d", wantCalls, len(client.seen))
	}
	for i, fields := range client.seen {
		plugins, ok := fields["plugins"]
		if !ok {
			t.Fatalf("complétion %d : champ supplémentaire \"plugins\" absent (%v)", i, fields)
		}
		if _, ok := plugins.([]any); !ok {
			t.Fatalf("complétion %d : \"plugins\" transmis tel quel attendu, obtenu %T", i, plugins)
		}
	}
}

func testAgentWithExtraFields() model.Agent {
	return model.Agent{
		MaxCompletionTokens: 256,
		ExtraFields: map[string]any{
			"plugins": []any{map[string]any{"id": "auto-router", "cost_tier": "medium"}},
		},
	}
}

// TestExtraFieldsInPlainStream : le chat sans outil est le cas nominal — les
// champs supplémentaires doivent accompagner la requête streamée.
func TestExtraFieldsInPlainStream(t *testing.T) {
	client := &extraFieldsRecordingClient{}
	agent := NewChatAgent(client)

	ch, err := agent.StreamReply(context.Background(), testAgentWithExtraFields(),
		[]model.Message{{Role: model.MessageRoleUser, Content: "bonjour"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, gotErr := drainChunks(t, ch); gotErr {
		t.Fatal("aucune erreur attendue")
	}

	assertExtraFields(t, client, 1)
}

// TestExtraFieldsInToolLoop : la boucle d'outils et sa conclusion émettent des
// complétions supplémentaires, invisibles de l'utilisateur — elles doivent
// porter les mêmes champs, sans quoi une réponse sur deux serait routée
// autrement.
func TestExtraFieldsInToolLoop(t *testing.T) {
	client := &extraFieldsRecordingClient{}
	agent := NewChatAgent(client)

	fields := testAgentWithExtraFields().ExtraFields
	ch, err := agent.streamWithTools(context.Background(),
		[]llm.Message{llm.NewMessage(llm.RoleUser, "bonjour")},
		[]llm.Tool{stubTool("résultat", nil)},
		toolLoopLimits{maxCompletionTokens: 256, maxIterations: 3, extraFields: fields})
	if err != nil {
		t.Fatal(err)
	}
	if _, gotErr := drainChunks(t, ch); gotErr {
		t.Fatal("aucune erreur attendue")
	}

	// Le client répond du texte dès la première complétion : la boucle s'arrête
	// là, sans conclusion.
	assertExtraFields(t, client, 1)
}

// TestExtraFieldsInConclusion : les variantes de conclusion sont construites à
// part (cf. conclusionAttempts) — la vérification porte donc sur elles
// directement, pour qu'un ajout de variante n'oublie pas les champs.
func TestExtraFieldsInConclusion(t *testing.T) {
	fields := testAgentWithExtraFields().ExtraFields
	for _, attempt := range conclusionAttempts([]llm.Message{llm.NewMessage(llm.RoleUser, "bonjour")}, nil, 256, "", fields) {
		opts := &llm.ChatCompletionOptions{}
		for _, fn := range attempt.opts {
			fn(opts)
		}
		if _, ok := opts.ExtraFields["plugins"]; !ok {
			t.Fatalf("variante de conclusion %q : champs supplémentaires absents", attempt.label)
		}
	}
}

// TestExtraFieldsInSideCompletions : résumé de contexte et brouillon de ticket
// passent par le même agent et doivent suivre la même configuration.
func TestExtraFieldsInSideCompletions(t *testing.T) {
	history := []model.Message{{Role: model.MessageRoleUser, Content: "bonjour"}}

	client := &extraFieldsRecordingClient{}
	agent := NewChatAgent(client)
	if _, err := agent.Summarize(context.Background(), testAgentWithExtraFields(), history); err != nil {
		t.Fatal(err)
	}
	assertExtraFields(t, client, 1)

	client = &extraFieldsRecordingClient{}
	agent = NewChatAgent(client)
	if _, _, _, err := agent.DraftTicket(context.Background(), testAgentWithExtraFields(), history, nil); err != nil {
		t.Fatal(err)
	}
	assertExtraFields(t, client, 1)
}
