package i18n

import (
	"context"
	"strings"
	"testing"

	"golang.org/x/text/language"
	"gopkg.in/yaml.v3"
)

// TestLocalizedFormeScalaire vérifie que la forme historique — un libellé
// unique — continue de fonctionner et vaut pour toutes les langues.
func TestLocalizedFormeScalaire(t *testing.T) {
	var doc struct {
		Label Localized `yaml:"label"`
	}
	if err := yaml.Unmarshal([]byte("label: GitHub\n"), &doc); err != nil {
		t.Fatalf("décodage: %v", err)
	}
	for _, tag := range Supported {
		if got := doc.Label.ResolveLang(tag.String()); got != "GitHub" {
			t.Errorf("%s: libellé = %q, attendu GitHub", tag, got)
		}
	}
	if doc.Label.Empty() {
		t.Error("libellé considéré vide alors qu'il est renseigné")
	}
}

// TestLocalizedFormeDictionnaire couvre la déclinaison par langue, le repli
// sur une langue renseignée quand la langue demandée manque, et la résolution
// depuis un contexte.
func TestLocalizedFormeDictionnaire(t *testing.T) {
	var doc struct {
		Label Localized `yaml:"label"`
	}
	raw := "label:\n  fr: Se connecter avec GitHub\n  en: Sign in with GitHub\n"
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("décodage: %v", err)
	}

	if got := doc.Label.ResolveLang("en"); got != "Sign in with GitHub" {
		t.Errorf("en = %q", got)
	}
	// L'espagnol n'est pas renseigné : plutôt qu'un bouton vide, on sert la
	// première langue supportée disponible.
	if got := doc.Label.ResolveLang("es"); got != "Se connecter avec GitHub" {
		t.Errorf("repli es = %q", got)
	}
	ctx := WithLanguage(context.Background(), language.English)
	if got := doc.Label.Resolve(ctx); got != "Sign in with GitHub" {
		t.Errorf("résolution par contexte = %q", got)
	}
}

// TestLocalizedRefuseUneLangueInconnue garantit qu'une faute de frappe dans un
// code de langue échoue au chargement de la configuration, et non des mois
// plus tard devant l'utilisateur concerné.
func TestLocalizedRefuseUneLangueInconnue(t *testing.T) {
	var doc struct {
		Label Localized `yaml:"label"`
	}
	err := yaml.Unmarshal([]byte("label:\n  de: Anmelden\n"), &doc)
	if err == nil {
		t.Fatal("langue non supportée acceptée")
	}
	if !strings.Contains(err.Error(), "de") {
		t.Errorf("le message devrait citer la langue fautive: %v", err)
	}
}

// TestLocalizedVide vérifie le signal de repli des appelants.
func TestLocalizedVide(t *testing.T) {
	var absent Localized
	if !absent.Empty() {
		t.Error("libellé absent non signalé comme vide")
	}
	if got := absent.ResolveLang("fr"); got != "" {
		t.Errorf("libellé absent = %q", got)
	}
	if !Static("").Empty() {
		t.Error("chaîne vide non signalée comme vide")
	}
}
