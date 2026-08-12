package config

import (
	"strings"
	"testing"
)

// TestValidateAgentExtraFields : un champ supplémentaire déclaré pour un
// provider qui ne le transmet pas serait perdu en silence — l'agent tournerait
// sur le routage par défaut du fournisseur en donnant à lire l'inverse dans la
// configuration. La validation doit donc refuser la combinaison au chargement.
func TestValidateAgentExtraFields(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		fields   map[string]any
		wantErr  string // sous-chaîne attendue ; vide ⇒ pas d'erreur
	}{
		{
			name:     "openai transmet les champs supplémentaires",
			provider: "openai",
			fields:   map[string]any{"plugins": []any{map[string]any{"id": "auto-router", "cost_tier": "medium"}}},
		},
		{
			name:     "mistral aussi",
			provider: "mistral",
			fields:   map[string]any{"reasoning_split": true},
		},
		{
			name:     "openrouter les ignorerait",
			provider: "openrouter",
			fields:   map[string]any{"plugins": []any{map[string]any{"id": "auto-router"}}},
			wantErr:  "extra_fields n'est pas transmis par le provider",
		},
		{
			name:     "sans champ supplémentaire, tout provider reste accepté",
			provider: "openrouter",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseValidConfig()
			cfg.Agents[0].Provider = tc.provider
			cfg.Agents[0].ExtraFields = tc.fields

			err := cfg.Validate()
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("configuration attendue valide, erreur : %v", err)
			case tc.wantErr != "" && err == nil:
				t.Fatalf("erreur attendue contenant %q, aucune obtenue", tc.wantErr)
			case tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr):
				t.Fatalf("erreur attendue contenant %q, obtenu %v", tc.wantErr, err)
			}
		})
	}
}
