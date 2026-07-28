package model

import (
	"edecan/internal/i18n"
	"reflect"
	"testing"
)

func TestTicketPolicyCandidateTemplates(t *testing.T) {
	bug := TicketTemplate{Name: "bug", Body: i18n.Static("## Contexte")}
	evolution := TicketTemplate{Name: "evolution", Body: i18n.Static("## Besoin")}
	premium := TicketTemplate{Name: "premium", Body: i18n.Static("## Demande")}
	bugPersona := TicketTemplate{Name: "bug", Body: i18n.Static("## Version persona")}

	cases := []struct {
		name    string
		policy  TicketPolicy
		matched Personas
		want    []TicketTemplate
	}{
		{
			name: "aucun modèle configuré",
			want: []TicketTemplate{},
		},
		{
			name:   "modèles du backend seuls",
			policy: TicketPolicy{Templates: []TicketTemplate{bug, evolution}},
			want:   []TicketTemplate{bug, evolution},
		},
		{
			name:    "les personas ajoutent leurs modèles à ceux du backend",
			policy:  TicketPolicy{Templates: []TicketTemplate{bug}},
			matched: Personas{{Name: "premium", TicketTemplates: []TicketTemplate{premium}}},
			want:    []TicketTemplate{bug, premium},
		},
		{
			name:    "un modèle homonyme de persona est ignoré (le backend fait autorité)",
			policy:  TicketPolicy{Templates: []TicketTemplate{bug}},
			matched: Personas{{Name: "p", TicketTemplates: []TicketTemplate{bugPersona, evolution}}},
			want:    []TicketTemplate{bug, evolution},
		},
		{
			name: "doublon entre deux personas dédupliqué",
			matched: Personas{
				{Name: "a", TicketTemplates: []TicketTemplate{premium}},
				{Name: "b", TicketTemplates: []TicketTemplate{premium, evolution}},
			},
			want: []TicketTemplate{premium, evolution},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.policy.CandidateTemplates(tc.matched)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("CandidateTemplates() = %v, attendu %v", got, tc.want)
			}
		})
	}
}

func TestTemplateByName(t *testing.T) {
	templates := []TicketTemplate{{Name: "bug"}, {Name: "evolution"}}

	if got := TemplateByName(templates, "evolution"); got == nil || got.Name != "evolution" {
		t.Fatalf("TemplateByName(evolution) = %v, attendu le modèle « evolution »", got)
	}
	if got := TemplateByName(templates, "inconnu"); got != nil {
		t.Fatalf("TemplateByName(inconnu) = %v, attendu nil", got)
	}
	if got := TemplateByName(nil, "bug"); got != nil {
		t.Fatalf("TemplateByName(nil, bug) = %v, attendu nil", got)
	}
}

func TestTicketPolicyTagsFor(t *testing.T) {
	cases := []struct {
		name     string
		policy   TicketPolicy
		template *TicketTemplate
		want     []string
	}{
		{
			name: "aucun tag",
		},
		{
			name:   "tags du backend seuls",
			policy: TicketPolicy{Tags: []string{"via-edecan"}},
			want:   []string{"via-edecan"},
		},
		{
			name:     "tags du modèle seuls",
			template: &TicketTemplate{Tags: []string{"bug"}},
			want:     []string{"bug"},
		},
		{
			name:     "union backend puis modèle, dédupliquée",
			policy:   TicketPolicy{Tags: []string{"via-edecan", "bug"}},
			template: &TicketTemplate{Tags: []string{"bug", "urgent"}},
			want:     []string{"via-edecan", "bug", "urgent"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.policy.TagsFor(tc.template)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("TagsFor() = %v, attendu %v", got, tc.want)
			}
		})
	}
}
