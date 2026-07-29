package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edecan/internal/auth"
	"edecan/internal/core/model"
	"edecan/internal/i18n"
	"edecan/internal/registry"
)

// newHomeTestHandlers monte des Handlers réduits au registre : ProjectHome
// n'appelle aucun service pour un projet chat-only.
func newHomeTestHandlers(homepage i18n.Localized) *Handlers {
	project := model.Project{
		ID:         "projet-a",
		Name:       "Projet A",
		Homepage:   homepage,
		Membership: []model.MembershipRule{{Pattern: "*@exemple.com", Role: model.RoleUser}},
	}
	return &Handlers{Registry: &registry.Registry{
		Projects:    []model.Project{project},
		ProjectByID: map[model.ProjectID]model.Project{project.ID: project},
		Personas: model.Personas{{
			Name:     "premium",
			Filters:  []string{"jean@exemple.com"},
			Homepage: i18n.Static("## Contrat premium"),
		}},
	}}
}

func getProjectHome(h *Handlers, email string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/projects/projet-a/home", nil)
	req.SetPathValue("slug", "projet-a")
	req = req.WithContext(auth.WithIdentity(req.Context(), &model.User{ID: 1, Email: email, DisplayName: "Jean"}))
	rec := httptest.NewRecorder()
	h.ProjectHome(rec, req)
	return rec
}

func TestProjectHomeRendersMarkdownAndPersonaSections(t *testing.T) {
	h := newHomeTestHandlers(i18n.Static("# Bienvenue\n\nDécrivez votre problème."))

	rec := getProjectHome(h, "jean@exemple.com")
	if rec.Code != http.StatusOK {
		t.Fatalf("attendu 200, obtenu %d", rec.Code)
	}
	body := rec.Body.String()
	// Le Markdown est rendu, celui du projet comme celui de la persona.
	for _, want := range []string{"<h1>Bienvenue</h1>", "<h2>Contrat premium</h2>"} {
		if !strings.Contains(body, want) {
			t.Fatalf("la page d'accueil devrait contenir %q", want)
		}
	}
}

func TestProjectHomeHidesPersonaSectionFromOthers(t *testing.T) {
	h := newHomeTestHandlers(i18n.Static("# Bienvenue"))

	body := getProjectHome(h, "marie@exemple.com").Body.String()
	if strings.Contains(body, "Contrat premium") {
		t.Fatal("la section d'une persona ne doit pas fuiter vers un utilisateur qui n'y correspond pas")
	}
}

func TestProjectHomeWithoutContentReturns404(t *testing.T) {
	h := newHomeTestHandlers(nil)

	// marie ne correspond à aucune persona : ce projet n'a pas de page
	// d'accueil pour elle, l'URL devinée ne doit rien servir.
	if got := getProjectHome(h, "marie@exemple.com").Code; got != http.StatusNotFound {
		t.Fatalf("attendu 404, obtenu %d", got)
	}
}
