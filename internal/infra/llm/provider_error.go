package llm

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/bornholm/genai/llm"
	"github.com/revrost/go-openrouter"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

// maxProviderMessageLength borne, en caractères, le message montré à
// l'utilisateur : certains fournisseurs y recopient la requête.
const maxProviderMessageLength = 500

// explainedByProvider joint à err le message du fournisseur, s'il en a donné un
// (cf. port.ProviderError). Sinon, retourne err inchangée.
func explainedByProvider(err error) error {
	// Une seule ligne : un retour chariot isolé couperait l'événement SSE qui
	// porte le message.
	message := strings.Join(strings.Fields(providerMessage(err)), " ")
	if message == "" {
		return err
	}
	return &port.ProviderError{Message: model.Truncate(message, maxProviderMessageLength), Err: err}
}

// providerMessage extrait le message d'une réponse d'erreur. Un corps illisible
// (page HTML d'un proxy, par exemple) n'en fournit aucun.
func providerMessage(err error) string {
	var apiErr *openrouter.APIError
	if errors.As(err, &apiErr) {
		// Le message d'OpenRouter est souvent générique ; celui du fournisseur
		// vers lequel il a routé, quand il le transmet, porte la cause.
		if apiErr.ProviderError != nil {
			if text, ok := apiErr.ProviderError.Message().(string); ok && text != "" {
				return text
			}
		}
		return apiErr.Message
	}
	var httpErr *llm.HTTPError
	if !errors.As(err, &httpErr) {
		return ""
	}
	var body struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if json.Unmarshal([]byte(httpErr.Body), &body) != nil {
		return ""
	}
	// OpenAI et ses compatibles rendent {"error": {"message": "…"}}, d'autres
	// {"error": "…"}, Mistral {"message": "…"}.
	var text string
	if json.Unmarshal(body.Error, &text) == nil && text != "" {
		return text
	}
	var detail struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body.Error, &detail) == nil && detail.Message != "" {
		return detail.Message
	}
	return body.Message
}
