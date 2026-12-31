package llm

import "testing"

func TestCleanTitle(t *testing.T) {
	tests := map[string]string{
		"Export CSV illisible":                                 "Export CSV illisible",
		"« Export CSV illisible »":                             "Export CSV illisible",
		"**Titre : Export CSV illisible.**":                    "Export CSV illisible",
		"\"Broken CSV export\"":                                "Broken CSV export",
		"# Title: Broken CSV export\nExplanation":              "Broken CSV export",
		"<think>Le sujet est…\nTitre: X</think>\n\nExport CSV": "Export CSV",
		"<think>raisonnement interrompu":                       "",
		"  \n ":                                                "",
		"Erreur 502 : que faire ?":                             "Erreur 502 : que faire ?",
	}
	for content, want := range tests {
		if got := cleanTitle(content); got != want {
			t.Errorf("cleanTitle(%q) = %q, attendu %q", content, got, want)
		}
	}
}
