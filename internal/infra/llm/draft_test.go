package llm

import (
	"context"
	"strings"
	"testing"

	"edecan/internal/core/model"
	"edecan/internal/i18n"
)

func TestParseDraft(t *testing.T) {
	cases := []struct {
		name         string
		content      string
		wantTitle    string
		wantBody     string
		wantTemplate string
	}{
		{
			name:      "format historique sans modèle",
			content:   "TITRE: Panne de connexion\n---\n## Contexte\nDétails.",
			wantTitle: "Panne de connexion",
			wantBody:  "## Contexte\nDétails.",
		},
		{
			name:         "format complet avec modèle choisi",
			content:      "MODELE: rapport-bug\nTITRE: Panne de connexion\n---\n## Contexte\nDétails.",
			wantTitle:    "Panne de connexion",
			wantBody:     "## Contexte\nDétails.",
			wantTemplate: "rapport-bug",
		},
		{
			name:         "modèle sans titre : corps conservé tel quel",
			content:      "MODELE: rapport-bug\nDu texte libre.",
			wantBody:     "Du texte libre.",
			wantTemplate: "rapport-bug",
		},
		{
			name:     "format inattendu : tout en corps",
			content:  "  Du texte libre sans préfixe.  ",
			wantBody: "Du texte libre sans préfixe.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			title, body, templateName := parseDraft(tc.content)
			if title != tc.wantTitle || body != tc.wantBody || templateName != tc.wantTemplate {
				t.Fatalf("parseDraft() = (%q, %q, %q), attendu (%q, %q, %q)",
					title, body, templateName, tc.wantTitle, tc.wantBody, tc.wantTemplate)
			}
		})
	}
}

func TestDraftInstruction(t *testing.T) {
	sans := draftInstruction(context.Background(), nil)
	if strings.Contains(sans, "MODELE:") {
		t.Fatalf("sans candidat, l'instruction ne doit pas demander de ligne MODELE :\n%s", sans)
	}

	avec := draftInstruction(context.Background(), []model.TicketTemplate{
		{Name: "rapport-bug", Label: i18n.Static("Rapport de bug"), Body: i18n.Static("## Étapes de reproduction")},
		{Name: "evolution", Label: i18n.Static("evolution"), Body: i18n.Static("## Besoin")},
	})
	for _, attendu := range []string{"MODELE:", "rapport-bug", "(Rapport de bug)", "evolution", "## Étapes de reproduction", "## Besoin"} {
		if !strings.Contains(avec, attendu) {
			t.Fatalf("instruction avec candidats : %q attendu dans\n%s", attendu, avec)
		}
	}
	// Un libellé identique à l'identifiant (repli du registre) n'est pas répété.
	if strings.Contains(avec, "(evolution)") {
		t.Fatalf("le libellé identique au nom ne doit pas être répété :\n%s", avec)
	}
}
