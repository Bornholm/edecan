package llm

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/bornholm/genai/llm"

	"edecan/internal/core/port"
)

func TestExplainedByProvider(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"chaîne":       {llm.NewHTTPError(403, `{"error":"Requête refusée : hors périmètre."}`+"\n"), "Requête refusée : hors périmètre."},
		"objet":        {llm.RateLimitError(429, `{"error":{"message":"Quota épuisé","type":"x"}}`), "Quota épuisé"},
		"racine":       {llm.NewHTTPError(422, `{"object":"error","message":"Modèle inconnu"}`), "Modèle inconnu"},
		"message vide": {llm.NewHTTPError(500, `{"error":{"code":1}}`), ""},
		"page HTML":    {llm.NewHTTPError(502, "<html>Bad Gateway</html>"), ""},
		"autre erreur": {errors.New("connexion refusée"), ""},
		"message long": {llm.NewHTTPError(400, `{"error":"`+strings.Repeat("a", 900)+`"}`), strings.Repeat("a", 499) + "…"},
	} {
		t.Run(name, func(t *testing.T) {
			err := fmt.Errorf("complétion: %w", explainedByProvider(fmt.Errorf("appel: %w", tc.err)))
			if !errors.Is(err, tc.err) {
				t.Error("erreur d'origine perdue")
			}
			var explained *port.ProviderError
			got := ""
			if errors.As(err, &explained) {
				got = explained.Message
			}
			if got != tc.want {
				t.Errorf("message = %q, attendu %q", got, tc.want)
			}
		})
	}
}
