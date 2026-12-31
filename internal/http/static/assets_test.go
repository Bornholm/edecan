package static

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func get(t *testing.T, target string, headers map[string]string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, req)
	return rec.Result()
}

func TestHandlerCachePolicy(t *testing.T) {
	const immutable = "public, max-age=31536000, immutable"
	tests := map[string]struct{ target, want string }{
		"version courante": {URL("js/app.js"), immutable},
		"sans version":     {"/static/js/app.js", "no-cache"},
		"version périmée":  {"/static/js/app.js?v=0000", "no-cache"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			res := get(t, tc.target, nil)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("statut = %d", res.StatusCode)
			}
			if got := res.Header.Get("Cache-Control"); got != tc.want {
				t.Errorf("Cache-Control = %q, attendu %q", got, tc.want)
			}
		})
	}
}

func TestHandlerRevalidates(t *testing.T) {
	for _, encoding := range []string{"", "gzip"} {
		headers := map[string]string{"Accept-Encoding": encoding}
		etag := get(t, "/static/js/app.js", headers).Header.Get("ETag")
		if etag == "" {
			t.Fatal("ETag absent")
		}
		headers["If-None-Match"] = etag
		if res := get(t, "/static/js/app.js", headers); res.StatusCode != http.StatusNotModified {
			t.Errorf("encodage %q : statut = %d, attendu 304", encoding, res.StatusCode)
		}
	}
}

func TestHandlerCompresses(t *testing.T) {
	plain := get(t, "/static/css/styles.css", nil)
	want, _ := io.ReadAll(plain.Body)
	if plain.Header.Get("Content-Encoding") != "" {
		t.Fatal("contenu compressé sans que le client l'accepte")
	}

	res := get(t, "/static/css/styles.css", map[string]string{"Accept-Encoding": "br, gzip"})
	if res.Header.Get("Content-Encoding") != "gzip" || res.Header.Get("Vary") != "Accept-Encoding" {
		t.Fatalf("en-têtes inattendus : %v", res.Header)
	}
	zr, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(zr); !bytes.Equal(got, want) {
		t.Error("le contenu décompressé diffère de l'original")
	}

	font := get(t, URL("fonts/figtree-latin.woff2"), map[string]string{"Accept-Encoding": "gzip"})
	if font.Header.Get("Content-Encoding") != "" || font.Header.Get("Content-Type") != "font/woff2" {
		t.Errorf("police : en-têtes inattendus : %v", font.Header)
	}
}

func TestHandlerNotFound(t *testing.T) {
	for _, target := range []string{"/static/", "/static/css/", "/static/css/absent.css", "/static/embed.go"} {
		if res := get(t, target, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s : statut = %d, attendu 404", target, res.StatusCode)
		}
	}
}

// La feuille servie doit être autonome : ni `@import` (un aller-retour de plus
// chacun), ni ressource tierce, et des polices versionnées.
func TestStylesheetIsSelfContained(t *testing.T) {
	css := string(assets[stylesheet].raw)
	for _, forbidden := range []string{"@import", "http://", "https://"} {
		if strings.Contains(css, forbidden) {
			t.Errorf("la feuille de styles contient %q", forbidden)
		}
	}
	for _, expected := range []string{"--color-primary:", ".edc-rail", "@font-face"} {
		if !strings.Contains(css, expected) {
			t.Errorf("la feuille de styles ne contient pas %q", expected)
		}
	}
	urls := regexp.MustCompile(`url\('\.\./(fonts/[^'?]+)([^']*)'\)`).FindAllStringSubmatch(css, -1)
	if len(urls) == 0 {
		t.Fatal("aucune police référencée")
	}
	for _, u := range urls {
		if got := Prefix + u[1] + u[2]; got != URL(u[1]) {
			t.Errorf("police non versionnée : %s", got)
		}
	}
}

func TestLoadRejectsBrokenStylesheet(t *testing.T) {
	tests := map[string]fstest.MapFS{
		"import absent": {"css/styles.css": {Data: []byte("@import './absent.css';\n")}},
		"import imbriqué": {
			"css/styles.css": {Data: []byte("@import './a.css';\n")},
			"css/a.css":      {Data: []byte("@import './b.css';\n")},
			"css/b.css":      {Data: []byte("a{}")},
		},
		"police absente": {"css/styles.css": {Data: []byte("a{src:url('../fonts/x.woff2')}")}},
	}
	for name, fsys := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := load(fsys); err == nil {
				t.Error("erreur attendue")
			}
		})
	}
}

func TestAcceptsGzip(t *testing.T) {
	tests := map[string]bool{
		"":                false,
		"gzip":            true,
		"br, GZIP;q=0.5":  true,
		"gzip;q=0":        false,
		"*;q=1, gzip;q=0": false,
		"*":               true,
		"br":              false,
		"gzip; q=0.0, br": false,
		"deflate, *;q=0":  false,
		"gzip;q=invalide": false,
	}
	for header, want := range tests {
		if got := acceptsGzip(header); got != want {
			t.Errorf("acceptsGzip(%q) = %v, attendu %v", header, got, want)
		}
	}
}
