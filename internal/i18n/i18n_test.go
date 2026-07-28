package i18n

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/text/language"
)

// TestCataloguesComplets vérifie que chaque langue supportée définit
// exactement les mêmes identifiants que la langue de référence — une clé
// oubliée dans une traduction n'apparaîtrait autrement qu'à l'exécution, sous
// forme d'identifiant brut affiché à l'utilisateur.
func TestCataloguesComplets(t *testing.T) {
	load := func(tag language.Tag) map[string]string {
		raw, err := locales.ReadFile("locales/active." + tag.String() + ".json")
		if err != nil {
			t.Fatalf("lecture du catalogue %s: %v", tag, err)
		}
		var messages map[string]string
		if err := json.Unmarshal(raw, &messages); err != nil {
			t.Fatalf("décodage du catalogue %s: %v", tag, err)
		}
		return messages
	}

	reference := load(DefaultLanguage)
	for _, tag := range Supported {
		if tag == DefaultLanguage {
			continue
		}
		messages := load(tag)
		for id := range reference {
			if _, ok := messages[id]; !ok {
				t.Errorf("catalogue %s: identifiant %q manquant", tag, id)
			}
		}
		for id := range messages {
			if _, ok := reference[id]; !ok {
				t.Errorf("catalogue %s: identifiant %q absent de la référence %s", tag, id, DefaultLanguage)
			}
		}
	}
}

// TestTSubstitue vérifie la traduction et l'injection de données de gabarit.
func TestTSubstitue(t *testing.T) {
	ctx := WithLanguage(context.Background(), language.Spanish)
	if got := T(ctx, "chat.session_number", "ID", "42"); !strings.Contains(got, "42") {
		t.Errorf("substitution absente: %q", got)
	}
	// Hors contexte localisé, la langue de référence s'applique plutôt qu'un
	// rendu vide.
	if got := T(context.Background(), "common.cancel"); got != "Annuler" {
		t.Errorf("repli sur %s attendu, obtenu %q", DefaultLanguage, got)
	}
	// Un identifiant inconnu est retourné tel quel — jamais d'échec de rendu.
	if got := T(ctx, "identifiant.inexistant"); got != "identifiant.inexistant" {
		t.Errorf("identifiant inconnu = %q", got)
	}
}

// TestMiddlewareNegocieLaLangue couvre l'ordre de priorité ?lang= > cookie >
// Accept-Language, et la mémorisation du choix explicite.
func TestMiddlewareNegocieLaLangue(t *testing.T) {
	tests := []struct {
		name       string
		target     string
		cookie     string
		accept     string
		want       string
		wantCookie bool
	}{
		{name: "défaut sans indice", target: "/", want: "fr"},
		{name: "accept-language", target: "/", accept: "es-ES,es;q=0.9", want: "es"},
		{name: "langue non supportée", target: "/", accept: "de-DE", want: "fr"},
		{name: "cookie prioritaire sur accept", target: "/", cookie: "en", accept: "es", want: "en"},
		{name: "query prioritaire sur cookie", target: "/?lang=es", cookie: "en", want: "es", wantCookie: true},
		{name: "query non supportée ignorée", target: "/?lang=de", accept: "en", want: "en"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			handler := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = Lang(r.Context())
			}))

			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if tt.cookie != "" {
				req.AddCookie(&http.Cookie{Name: CookieName, Value: tt.cookie})
			}
			if tt.accept != "" {
				req.Header.Set("Accept-Language", tt.accept)
			}

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if got != tt.want {
				t.Errorf("langue = %q, attendu %q", got, tt.want)
			}

			var stored string
			for _, c := range rec.Result().Cookies() {
				if c.Name == CookieName {
					stored = c.Value
				}
			}
			switch {
			case tt.wantCookie && stored != tt.want:
				t.Errorf("cookie = %q, attendu %q", stored, tt.want)
			case !tt.wantCookie && stored != "":
				t.Errorf("cookie posé sans choix explicite: %q", stored)
			}
		})
	}
}
