package config

import (
	"edecan/internal/i18n"
	"strings"
	"testing"
)

// baseValidConfigAvecBackend étend baseValidConfig d'un backend de tickets
// gitea minimal, nécessaire aux tests des modèles de tickets référencés
// depuis un backend.
func baseValidConfigAvecBackend() *Config {
	cfg := baseValidConfig()
	cfg.TicketBackends = []TicketBackendConfig{{
		Name:  "backend-a",
		Type:  "gitea",
		Gitea: &GiteaBackendConfig{BaseURL: "https://gitea.exemple.com", Token: "t", Owner: "o", Repo: "r"},
	}}
	return cfg
}

func TestValidateTicketTemplates(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(cfg *Config)
		wantErr string // sous-chaîne attendue ; vide ⇒ pas d'erreur
	}{
		{
			name: "modèles valides référencés par un backend et une persona",
			mutate: func(cfg *Config) {
				cfg.TicketTemplates = []TicketTemplateConfig{
					{Name: "bug", Body: i18n.Static("## Contexte"), Tags: []string{"bug"}},
					{Name: "evolution", Body: i18n.Static("## Besoin"), Tags: []string{"enhancement"}},
				}
				cfg.TicketBackends[0].TicketTemplates = []string{"bug", "evolution"}
				cfg.TicketBackends[0].Tags = []string{"via-edecan"}
				cfg.Personas = []PersonaConfig{{
					Name: "p", Prompt: "ctx", Filters: []string{"*@exemple.com"}, TicketTemplates: []string{"bug"},
				}}
			},
		},
		{
			name: "modèle sans nom",
			mutate: func(cfg *Config) {
				cfg.TicketTemplates = []TicketTemplateConfig{{Body: i18n.Static("## Contexte")}}
			},
			wantErr: "sans nom",
		},
		{
			name: "modèle sans body",
			mutate: func(cfg *Config) {
				cfg.TicketTemplates = []TicketTemplateConfig{{Name: "bug"}}
			},
			wantErr: "body requis",
		},
		{
			name: "modèles homonymes",
			mutate: func(cfg *Config) {
				cfg.TicketTemplates = []TicketTemplateConfig{
					{Name: "bug", Body: i18n.Static("a")},
					{Name: "bug", Body: i18n.Static("b")},
				}
			},
			wantErr: "nom dupliqué",
		},
		{
			name: "tag vide sur un modèle",
			mutate: func(cfg *Config) {
				cfg.TicketTemplates = []TicketTemplateConfig{{Name: "bug", Body: i18n.Static("a"), Tags: []string{""}}}
			},
			wantErr: "tag vide",
		},
		{
			name: "tag vide sur un backend",
			mutate: func(cfg *Config) {
				cfg.TicketBackends[0].Tags = []string{""}
			},
			wantErr: "tag vide",
		},
		{
			name: "backend référençant un modèle inexistant",
			mutate: func(cfg *Config) {
				cfg.TicketBackends[0].TicketTemplates = []string{"inconnu"}
			},
			wantErr: "ticket_template \"inconnu\" introuvable",
		},
		{
			name: "persona référençant un modèle inexistant",
			mutate: func(cfg *Config) {
				cfg.Personas = []PersonaConfig{{
					Name: "p", Prompt: "ctx", Filters: []string{"*@exemple.com"}, TicketTemplates: []string{"inconnu"},
				}}
			},
			wantErr: "ticket_template \"inconnu\" introuvable",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseValidConfigAvecBackend()
			tc.mutate(cfg)
			err := cfg.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, attendu nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() = %v, attendu une erreur contenant %q", err, tc.wantErr)
			}
		})
	}
}
