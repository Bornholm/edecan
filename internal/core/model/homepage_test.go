package model

import (
	"testing"

	"edecan/internal/i18n"
)

func TestProjectHomepageContent(t *testing.T) {
	personas := Personas{
		{Name: "global", Filters: []string{"*@exemple.com"}, Homepage: i18n.Localized{"fr": "Section globale", "en": "Global section"}},
		{Name: "sans-accueil", Filters: []string{"*@exemple.com"}, Prompt: "ctx"},
		{Name: "premium", Filters: []string{"jean@exemple.com"}, Projects: []ProjectID{"projet-a"}, Homepage: i18n.Static("Section premium")},
	}

	cases := []struct {
		name     string
		homepage i18n.Localized
		lang     string
		email    string
		want     string
	}{
		{
			name:     "contenu du projet puis sections des personas correspondantes",
			homepage: i18n.Localized{"fr": "Bienvenue", "en": "Welcome"},
			lang:     "fr",
			email:    "jean@exemple.com",
			want:     "Bienvenue\n\nSection globale\n\nSection premium",
		},
		{
			name:     "chaque section est résolue dans la langue demandée",
			homepage: i18n.Localized{"fr": "Bienvenue", "en": "Welcome"},
			lang:     "en",
			email:    "marie@exemple.com",
			want:     "Welcome\n\nGlobal section",
		},
		{
			name:     "projet sans contenu : seules les sections des personas",
			homepage: nil,
			lang:     "fr",
			email:    "marie@exemple.com",
			want:     "Section globale",
		},
		{
			name:     "aucun contenu, ni projet ni persona correspondante",
			homepage: nil,
			lang:     "fr",
			email:    "paul@autre.com",
			want:     "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			project := Project{ID: "projet-a", Homepage: tc.homepage}
			matched := personas.Resolve(project.ID, matcherFor(tc.email))

			if got := project.HomepageContent(tc.lang, matched); got != tc.want {
				t.Fatalf("HomepageContent() = %q, attendu %q", got, tc.want)
			}
			if got, want := project.HasHomepage(matched), tc.want != ""; got != want {
				t.Fatalf("HasHomepage() = %v, attendu %v", got, want)
			}
		})
	}
}
