package static

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

func file(content string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(content)} }

func TestLoadTheme(t *testing.T) {
	embedded := assets
	t.Cleanup(func() { assets = embedded })

	if ThemeStylesheet() != "" || ThemeLogo() != "" {
		t.Fatal("un thème est actif sans avoir été chargé")
	}

	err := LoadTheme(fstest.MapFS{
		"theme.css":             file("@import './fonts/fonts.css';\n:root{--color-primary:#123456;background:url(img/fond.svg)}"),
		"fonts/fonts.css":       file("@font-face{src:url('./a.woff2')}"),
		"fonts/a.woff2":         file("police"),
		"img/fond.svg":          file("<svg/>"),
		"logo.png":              file("png"),
		"notes.md":              file("privé"),
		".git/config.css":       file("privé"),
		"..data/theme.css":      file("privé"),
		"img/.sauvegarde/x.svg": file("privé"),
	})
	if err != nil {
		t.Fatal(err)
	}

	res := get(t, ThemeStylesheet(), nil)
	css, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("feuille du thème : %d, %v", res.StatusCode, res.Header)
	}
	for _, want := range []string{"--color-primary:#123456", "url('/static/theme/fonts/a.woff2?v=", "url('/static/theme/img/fond.svg?v="} {
		if !strings.Contains(string(css), want) {
			t.Errorf("%q absent de la feuille : %s", want, css)
		}
	}
	if logo := get(t, ThemeLogo(), nil); logo.StatusCode != http.StatusOK || logo.Header.Get("Content-Type") != "image/png" {
		t.Errorf("logo : %d, %v", logo.StatusCode, logo.Header)
	}
	for _, private := range []string{"notes.md", ".git/config.css", "..data/theme.css", "img/.sauvegarde/x.svg"} {
		if res := get(t, "/static/theme/"+private, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s est servi", private)
		}
	}
	if res := get(t, URL("css/styles.css"), nil); res.StatusCode != http.StatusOK {
		t.Error("la feuille d'edecán n'est plus servie")
	}

	// Un thème remplace le précédent en entier.
	if err := LoadTheme(fstest.MapFS{"theme.css": file(":root{}")}); err != nil {
		t.Fatal(err)
	}
	if ThemeLogo() != "" {
		t.Error("le logo du thème précédent est resté")
	}
}

func TestLoadThemeRejectsBrokenTheme(t *testing.T) {
	embedded := assets
	t.Cleanup(func() { assets = embedded })

	for name, fsys := range map[string]fstest.MapFS{
		"vide":                          {},
		"police absente":                {"theme.css": file("@font-face{src:url(a.woff2)}")},
		"import d'une feuille d'edecán": {"theme.css": file("@import './../css/styles.css';\n")},
		"fichier d'edecán":              {"theme.css": file("a{src:url(../fonts/figtree-latin.woff2)}")},
		"import distant":                {"theme.css": file("@import url('https://example.test/x.css');")},
	} {
		if err := LoadTheme(fsys); err == nil {
			t.Errorf("%s : erreur attendue", name)
		}
	}
	if ThemeStylesheet() != "" {
		t.Error("un thème refusé reste actif")
	}
	if res := get(t, URL("css/styles.css"), nil); res.StatusCode != http.StatusOK {
		t.Error("un thème refusé a retiré la feuille d'edecán")
	}
}
