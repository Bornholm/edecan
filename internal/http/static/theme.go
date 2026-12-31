package static

import (
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
)

const (
	// themePrefix est le chemin des fichiers d'un thème parmi les assets.
	themePrefix     = "theme/"
	themeStylesheet = themePrefix + "theme.css"
)

// themeTypes sont les seuls fichiers d'un thème à être servis : son répertoire
// peut contenir autre chose (notes, sources d'un logo), qui n'a pas à devenir
// public.
var themeTypes = []string{".css", ".woff2", ".woff", ".ttf", ".otf", ".svg", ".png", ".webp", ".jpg", ".jpeg"}

// themeLogos sont les noms reconnus pour le logo d'un thème, par préférence.
var themeLogos = []string{"logo.svg", "logo.webp", "logo.png"}

// LoadTheme ajoute aux assets le thème contenu dans fsys : une feuille
// theme.css, chargée après celle d'edecán dont elle redéfinit les jetons, et les
// fichiers qu'elle emploie. À appeler avant de servir la première requête.
//
// Une erreur laisse les assets inchangés. Elle doit empêcher le démarrage, comme
// toute configuration invalide : une police ou une feuille absente ne se verrait
// sinon qu'à l'écran.
func LoadTheme(fsys fs.FS) error {
	// Assemblé à part : la feuille du thème ne peut viser que ses fichiers, pas
	// ceux d'edecán, qu'un `@import` retirerait des adresses servies.
	theme := make(map[string]*asset)
	err := addFiles(theme, fsys, themePrefix, func(name string) bool {
		// Les répertoires cachés comptent aussi : un ConfigMap Kubernetes monte
		// ses fichiers en double sous « ..data ».
		return !strings.HasPrefix(name, ".") && !strings.Contains(name, "/.") &&
			slices.Contains(themeTypes, strings.ToLower(path.Ext(name)))
	})
	if err != nil {
		return fmt.Errorf("thème: %w", err)
	}
	if err := bundle(themeStylesheet, theme); err != nil {
		return fmt.Errorf("thème: %w", err)
	}
	loaded := maps.Clone(assets)
	maps.DeleteFunc(loaded, func(name string, _ *asset) bool { return strings.HasPrefix(name, themePrefix) })
	maps.Copy(loaded, theme)
	assets = loaded
	return nil
}

// ThemeStylesheet retourne l'adresse de la feuille du thème, vide sans thème.
func ThemeStylesheet() string { return optionalURL(themeStylesheet) }

// ThemeLogo retourne l'adresse du logo du thème, vide s'il n'en a pas.
func ThemeLogo() string {
	for _, name := range themeLogos {
		if u := optionalURL(themePrefix + name); u != "" {
			return u
		}
	}
	return ""
}

func optionalURL(name string) string {
	a, ok := assets[name]
	if !ok {
		return ""
	}
	return a.url(name)
}
