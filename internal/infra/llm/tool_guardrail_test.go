package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/bornholm/genai/llm"
	"github.com/revrost/go-openrouter"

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

// TestProviderErrorAttrsExtractsMetadata : le message d'une APIError OpenRouter
// ne rend que le laconique retour du backend ; les métadonnées (backend
// réellement routé, corps brut) doivent être extraites pour les journaux, sans
// quoi un 400 reste indiagnosticable.
func TestProviderErrorAttrsExtractsMetadata(t *testing.T) {
	metadata := openrouter.Metadata{"provider_name": "un-backend"}
	providerErr := openrouter.ProviderError{"message": "Backend request failed with status 400"}
	err := fmt.Errorf("complétion: %w", &openrouter.APIError{
		Code:           400,
		Message:        "erreur",
		HTTPStatusCode: 400,
		Metadata:       &metadata,
		ProviderError:  &providerErr,
	})

	attrs := fmt.Sprint(providerErrorAttrs(err))
	for _, want := range []string{"provider_status", "un-backend", "Backend request failed"} {
		if !strings.Contains(attrs, want) {
			t.Fatalf("attribut %q absent des journaux: %s", want, attrs)
		}
	}

	if providerErrorAttrs(errors.New("erreur quelconque")) != nil {
		t.Fatal("une erreur non-OpenRouter ne doit produire aucun attribut")
	}
}

// bulkyToolClient demande sans relâche un outil, jusqu'à ce que la consigne de
// conclusion lui soit injectée.
type bulkyToolClient struct {
	autoCalls      int
	sawInstruction bool
}

func (c *bulkyToolClient) ChatCompletion(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	opts := &llm.ChatCompletionOptions{}
	for _, fn := range funcs {
		fn(opts)
	}
	if len(opts.Messages) > 0 && opts.Messages[len(opts.Messages)-1].Content() == forceAnswerInstruction(ctx) {
		c.sawInstruction = true
		return stubResponse{content: "conclusion avec ce qui a été collecté"}, nil
	}
	c.autoCalls++
	return toolCallResponse(), nil
}

func (c *bulkyToolClient) ChatCompletionStream(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	panic("non utilisé")
}

func (c *bulkyToolClient) Embeddings(ctx context.Context, inputs []string, funcs ...llm.EmbeddingsOptionFunc) (llm.EmbeddingsResponse, error) {
	panic("non utilisé")
}

func (c *bulkyToolClient) Transcription(ctx context.Context, audio []byte, funcs ...llm.TranscriptionOptionFunc) (llm.TranscriptionResponse, error) {
	panic("non utilisé")
}

// TestStreamWithToolsStopsOnToolContextBudget : des résultats individuellement
// sous la borne par appel saturent tout de même la fenêtre du modèle en
// s'accumulant. Le budget cumulé doit clore la boucle bien avant le plafond
// d'itérations, et l'agent conclure avec ce qu'il a.
func TestStreamWithToolsStopsOnToolContextBudget(t *testing.T) {
	client := &bulkyToolClient{}
	agent := NewChatAgent(client)

	// 4 000 octets par appel, budget cumulé de 10 000 : la boucle doit s'arrêter
	// au 3e appel, très en deçà des 50 itérations autorisées.
	ch, err := agent.streamWithTools(context.Background(),
		[]llm.Message{llm.NewMessage(llm.RoleUser, "cherche")},
		[]llm.Tool{stubTool(strings.Repeat("a", 4000), nil)},
		toolLoopLimits{maxCompletionTokens: 256, maxIterations: 50, maxToolContextBytes: 10000})
	if err != nil {
		t.Fatal(err)
	}

	content, gotErr := drainChunks(t, ch)

	if gotErr {
		t.Fatal("l'épuisement du budget de contexte doit produire une conclusion, pas une erreur")
	}
	if !client.sawInstruction {
		t.Fatal("la consigne de conclusion doit être injectée quand le budget est épuisé")
	}
	if content != "conclusion avec ce qui a été collecté" {
		t.Fatalf("conclusion attendue, obtenu %q", content)
	}
	if client.autoCalls != 3 {
		t.Fatalf("attendu 3 appels d'outils avant clôture (4000 octets, budget 10000), obtenu %d", client.autoCalls)
	}
}

// TestStreamWithToolsUnlimitedToolContext : budget nul ⇒ aucune borne cumulée,
// seul le plafond d'itérations s'applique.
func TestStreamWithToolsUnlimitedToolContext(t *testing.T) {
	client := &bulkyToolClient{}
	agent := NewChatAgent(client)

	ch, err := agent.streamWithTools(context.Background(),
		[]llm.Message{llm.NewMessage(llm.RoleUser, "cherche")},
		[]llm.Tool{stubTool(strings.Repeat("a", 4000), nil)},
		toolLoopLimits{maxCompletionTokens: 256, maxIterations: 5})
	if err != nil {
		t.Fatal(err)
	}
	drainChunks(t, ch)

	if client.autoCalls != 5 {
		t.Fatalf("sans budget cumulé, les 5 itérations doivent être consommées, obtenu %d", client.autoCalls)
	}
}

// toolCallingConcluderClient refuse de conclure tant que les outils lui restent
// accessibles : il redemande un outil (contenu vide) à la consigne de
// conclusion, et ne rédige que lorsque ToolChoiceNone les lui interdit.
type toolCallingConcluderClient struct {
	sawToolChoiceNone bool
	conclusions       int
}

func (c *toolCallingConcluderClient) ChatCompletion(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	opts := &llm.ChatCompletionOptions{}
	for _, fn := range funcs {
		fn(opts)
	}
	if opts.ToolChoice == llm.ToolChoiceNone {
		c.sawToolChoiceNone = true
		return stubResponse{content: "réponse rédigée sans outils"}, nil
	}
	if len(opts.Messages) > 0 && opts.Messages[len(opts.Messages)-1].Content() == forceAnswerInstruction(ctx) {
		// Consigne reçue, mais le modèle rappelle un outil au lieu de répondre.
		c.conclusions++
		return toolCallResponse(), nil
	}
	return toolCallResponse(), nil
}

func (c *toolCallingConcluderClient) ChatCompletionStream(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	panic("non utilisé")
}

func (c *toolCallingConcluderClient) Embeddings(ctx context.Context, inputs []string, funcs ...llm.EmbeddingsOptionFunc) (llm.EmbeddingsResponse, error) {
	panic("non utilisé")
}

func (c *toolCallingConcluderClient) Transcription(ctx context.Context, audio []byte, funcs ...llm.TranscriptionOptionFunc) (llm.TranscriptionResponse, error) {
	panic("non utilisé")
}

// TestStreamWithToolsForbidsToolsWhenConclusionRefused : un modèle qui répond à
// la consigne de conclusion par un nouvel appel d'outil n'est pas un modèle
// muet — sans repli, son contenu vide s'affichait comme « aucune réponse
// produite » alors qu'il n'avait jamais tenté de répondre.
func TestStreamWithToolsForbidsToolsWhenConclusionRefused(t *testing.T) {
	client := &toolCallingConcluderClient{}
	agent := NewChatAgent(client)

	ch, err := agent.streamWithTools(context.Background(),
		[]llm.Message{llm.NewMessage(llm.RoleUser, "cherche")},
		[]llm.Tool{stubTool("aucun résultat", nil)},
		toolLoopLimits{maxCompletionTokens: 256, maxIterations: 2})
	if err != nil {
		t.Fatal(err)
	}

	content, gotErr := drainChunks(t, ch)

	if gotErr {
		t.Fatal("le refus de conclure doit déclencher une relance, pas une erreur")
	}
	if !client.sawToolChoiceNone {
		t.Fatal("les outils doivent être interdits au niveau du protocole pour la relance")
	}
	if content != "réponse rédigée sans outils" {
		t.Fatalf("réponse de relance attendue, obtenu %q", content)
	}
}

// reasoningOnlyClient reproduit le comportement mesuré avec mimo-v2.5 : à la
// consigne de conclusion, le modèle rédige dans son canal de raisonnement et
// laisse le contenu vide. Il ne répond que lorsque ce canal lui est retiré.
type reasoningOnlyClient struct {
	conclusionCalls int
}

func (c *reasoningOnlyClient) ChatCompletion(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	opts := &llm.ChatCompletionOptions{}
	for _, fn := range funcs {
		fn(opts)
	}
	concluding := len(opts.Messages) > 0 && opts.Messages[len(opts.Messages)-1].Content() == forceAnswerInstruction(ctx)
	if !concluding {
		return toolCallResponse(), nil
	}

	c.conclusionCalls++
	if opts.Reasoning != nil && opts.Reasoning.Enabled != nil && !*opts.Reasoning.Enabled {
		return stubResponse{content: "je n'ai pas trouvé cette procédure"}, nil
	}
	// Raisonnement fourni, contenu vide, aucun appel d'outil.
	return reasoningResponse{reasoning: "The user is asking about..."}, nil
}

func (c *reasoningOnlyClient) ChatCompletionStream(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	panic("non utilisé")
}

func (c *reasoningOnlyClient) Embeddings(ctx context.Context, inputs []string, funcs ...llm.EmbeddingsOptionFunc) (llm.EmbeddingsResponse, error) {
	panic("non utilisé")
}

func (c *reasoningOnlyClient) Transcription(ctx context.Context, audio []byte, funcs ...llm.TranscriptionOptionFunc) (llm.TranscriptionResponse, error) {
	panic("non utilisé")
}

// TestStreamWithToolsSkipsIrrelevantFallback : un contenu vide accompagné d'un
// raisonnement mais d'aucun appel d'outil désigne le canal de raisonnement. La
// variante « outils interdits » ne changerait rien et ne doit pas être tentée
// en premier : chaque complétion inutile se paie en dizaines de secondes.
func TestStreamWithToolsSkipsIrrelevantFallback(t *testing.T) {
	client := &reasoningOnlyClient{}
	agent := NewChatAgent(client)

	ch, err := agent.streamWithTools(context.Background(),
		[]llm.Message{llm.NewMessage(llm.RoleUser, "cherche")},
		[]llm.Tool{stubTool("aucun résultat", nil)},
		toolLoopLimits{maxCompletionTokens: 256, maxIterations: 2})
	if err != nil {
		t.Fatal(err)
	}

	content, gotErr := drainChunks(t, ch)

	if gotErr {
		t.Fatal("le repli doit produire une réponse, pas une erreur")
	}
	if content != "je n'ai pas trouvé cette procédure" {
		t.Fatalf("réponse du repli attendue, obtenu %q", content)
	}
	if client.conclusionCalls != 2 {
		t.Fatalf("attendu 2 conclusions (consigne puis raisonnement désactivé), obtenu %d", client.conclusionCalls)
	}
}
