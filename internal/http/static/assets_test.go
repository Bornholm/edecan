package static

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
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
	// Une url() désigne un fichier servi, dans sa version actuelle, un fragment
	// ou une donnée.
	for _, ref := range cssURL.FindAllStringSubmatch(css, -1) {
		address, _, _ := strings.Cut(ref[1], "#")
		name, _, _ := strings.Cut(strings.TrimPrefix(address, Prefix), "?")
		served := assets[name] != nil && assets[name].url(name) == address
		if !served && address != "" && !strings.HasPrefix(address, "data:") {
			t.Errorf("adresse tierce, absente ou non versionnée : %s", ref[0])
		}
	}
	// Hors de celles-ci, rien ne doit pouvoir déclencher un téléchargement.
	rest := strings.ToLower(cssURL.ReplaceAllString(css, ""))
	for _, forbidden := range []string{"url(", "@import", "//", "image-set(", "image("} {
		if strings.Contains(rest, forbidden) {
			t.Errorf("la feuille de styles contient %q", forbidden)
		}
	}
	for _, expected := range []string{"--color-primary:", ".edc-rail", "@font-face"} {
		if !strings.Contains(css, expected) {
			t.Errorf("la feuille de styles ne contient pas %q", expected)
		}
	}
	if !strings.Contains(css, "url('"+URL("fonts/figtree-latin.woff2")+"')") {
		t.Error("police non versionnée")
	}
}

// colorNames sont les couleurs nommées du CSS.
var colorNames = strings.Fields(`aliceblue antiquewhite aqua aquamarine azure beige bisque black blanchedalmond blue blueviolet
	brown burlywood cadetblue chartreuse chocolate coral cornflowerblue cornsilk crimson cyan
	darkblue darkcyan darkgoldenrod darkgr[ae]y darkgreen darkkhaki darkmagenta darkolivegreen
	darkorange darkorchid darkred darksalmon darkseagreen darkslateblue darkslategr[ae]y
	darkturquoise darkviolet deeppink deepskyblue dimgr[ae]y dodgerblue firebrick floralwhite
	forestgreen fuchsia gainsboro ghostwhite gold goldenrod gr[ae]y green greenyellow honeydew
	hotpink indianred indigo ivory khaki lavender lavenderblush lawngreen lemonchiffon lightblue
	lightcoral lightcyan lightgoldenrodyellow lightgr[ae]y lightgreen lightpink lightsalmon
	lightseagreen lightskyblue lightslategr[ae]y lightsteelblue lightyellow lime limegreen linen
	magenta maroon mediumaquamarine mediumblue mediumorchid mediumpurple mediumseagreen
	mediumslateblue mediumspringgreen mediumturquoise mediumvioletred midnightblue mintcream
	mistyrose moccasin navajowhite navy oldlace olive olivedrab orange orangered orchid
	palegoldenrod palegreen paleturquoise palevioletred papayawhip peachpuff peru pink plum
	powderblue purple rebeccapurple red rosybrown royalblue saddlebrown salmon sandybrown seagreen
	seashell sienna silver skyblue slateblue slategr[ae]y snow springgreen steelblue tan teal
	thistle tomato turquoise violet wheat white whitesmoke yellow yellowgreen`)

// Une couleur écrite en dur dans un composant échapperait aux thèmes.
func TestComponentsUseColorTokens(t *testing.T) {
	value := regexp.MustCompile(`(?i)[:\s,(](?:#[0-9a-f]{3,8}\b|(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color|color-mix|light-dark)\(|(?:` +
		strings.Join(colorNames, "|") + `)\s*(?:[;,)!]|$))`)
	// Les déclarations seulement : un sélecteur peut ressembler à une couleur.
	block := regexp.MustCompile(`\{([^{}]*)\}`)
	hardcoded := func(css string) string {
		for _, declarations := range block.FindAllStringSubmatch(css, -1) {
			if found := value.FindString(declarations[1]); found != "" {
				return found
			}
		}
		return ""
	}
	for sample, want := range map[string]bool{
		"a{color: White;}": true, "a{color:#fff}": true, "a{color:#ABC!important;}": true, "a{color:oklch(50% 0 0)}": true,
		"a{border:1px solid black;}": true, "a{color:color-mix(in srgb, var(--a), var(--b))}": true, "a{fill:rebeccapurple}": true,
		"a{white-space:nowrap;color:var(--fg-1);background:transparent}": false, "#edc-content{color:inherit}": false,
		"#edc a{color:inherit}": false, "p #abc, #def {color:inherit}": false, "a{border-color:#fff #000}": true, "a{background:#abc url(x.png) no-repeat}": true,
	} {
		if got := hardcoded(sample); (got != "") != want {
			t.Errorf("motif sur %q : %q", sample, got)
		}
	}
	// Les jetons, seuls à définir des couleurs, sont dans css/tokens.
	sheets, err := fs.Glob(files, "css/*.css")
	if err != nil || len(sheets) == 0 {
		t.Fatal(sheets, err)
	}
	for _, sheet := range sheets {
		raw, err := files.ReadFile(sheet)
		if err != nil {
			t.Fatal(err)
		}
		if color := hardcoded(string(cssComment.ReplaceAll(raw, nil))); color != "" {
			t.Errorf("couleur en dur dans %s : %s", sheet, color)
		}
	}
}

func TestContentType(t *testing.T) {
	for name, want := range map[string]string{
		"a.woff2": "font/woff2", "a.woff": "font/woff", "a.ttf": "font/ttf", "a.otf": "font/otf",
		"Logo.SVG": "image/svg+xml", "a.PNG": "image/png", "a.jpg": "image/jpeg", "a.jpeg": "image/jpeg", "a.webp": "image/webp",
		"a.css": "text/css; charset=utf-8", "a.inconnu": "application/octet-stream",
	} {
		if got := contentType(name); got != want {
			t.Errorf("contentType(%q) = %q, attendu %q", name, got, want)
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
		"police absente":        {"css/styles.css": {Data: []byte("a{src:url('../fonts/x.woff2')}")}},
		"majuscules":            {"css/styles.css": {Data: []byte("a{background:URL(x.svg)}")}},
		"import tardif":         {"css/styles.css": {Data: []byte("a{}\n@import './a.css';")}, "css/a.css": {Data: []byte("a{}")}},
		"import sous condition": {"css/styles.css": {Data: []byte("@import './a.css' print;")}, "css/a.css": {Data: []byte("a{}")}},
		"import distant":        {"css/styles.css": {Data: []byte("@import url(https://example.test/a.css);")}},
		"image absente":         {"css/styles.css": {Data: []byte("a{background:url(x.svg)}")}},
		// Un dossier n'est pas un fichier servi. Les feuilles embarquées étant
		// chargées à l'initialisation du paquet, ces tests-ci échoueraient avant
		// qu'un tel binaire soit livré.
		"dossier parent": {"css/styles.css": {Data: []byte("a{clip-path:url('../#clip')}")}},
		"dossier":        {"css/styles.css": {Data: []byte("a{mask:url('img/#x')}")}, "css/img/x.svg": {Data: []byte("<svg/>")}},
	}
	for name, fsys := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := load(fsys); err == nil {
				t.Error("erreur attendue")
			}
		})
	}
}

// Une URL est relative à la feuille qui la porte, pas à celle qui l'importe.
func TestLoadVersionsURLs(t *testing.T) {
	loaded, err := load(fstest.MapFS{
		"css/styles.css":   {Data: []byte("@import './tokens/a.css';\n/* url(absent.png) */b{mask:url(\"../img/x.svg#g\")}")},
		"css/tokens/a.css": {Data: []byte("a{src:URL( ../../img/x.svg )}i{src:url(data:image/png;base64,AA==)}u{fill:url(#g)}")},
		"img/x.svg":        {Data: []byte("<svg/>")},
	})
	if err != nil {
		t.Fatal(err)
	}
	image := "url('" + loaded["img/x.svg"].url("img/x.svg") + "')"
	want := "a{src:" + image + "}i{src:url(data:image/png;base64,AA==)}u{fill:url(#g)}\nb{mask:" + strings.Replace(image, "')", "#g')", 1) + "}"
	if got := string(loaded[stylesheet].raw); got != want {
		t.Errorf("feuille = %s\nattendu %s", got, want)
	}
	if _, ok := loaded["css/tokens/a.css"]; ok {
		t.Error("une feuille assemblée reste servie seule")
	}
}

func TestLoadImportSpellings(t *testing.T) {
	for _, rule := range []string{
		`@import './a.css';`, `@import "./a.css";`, `@import 'a.css';`, `  @IMPORT  "a.css" ;`, `@import url(a.css);`, `@import url( "./a.css" );`,
		"\ufeff@import './a.css';", `@charset "UTF-8"; @import './a.css';`, "/* @import './absent.css'; */\r\n@import './a.css';\r\n",
	} {
		loaded, err := load(fstest.MapFS{
			"css/styles.css": {Data: []byte(rule + `b{content:"x\";@import y"}i{content:'{@import'}`)},
			"css/a.css":      {Data: []byte("/* sans @import */a{}")},
		})
		if err != nil {
			t.Errorf("%q : %v", rule, err)
			continue
		}
		if got := string(loaded[stylesheet].raw); got != "a{}\n"+`b{content:"x\";@import y"}i{content:'{@import'}` {
			t.Errorf("%q : feuille = %q", rule, got)
		}
	}

	_, err := load(fstest.MapFS{"css/styles.css": {Data: []byte("a{}\n@import \"./tard.css\";")}})
	if err == nil || !strings.Contains(err.Error(), `@import "./tard.css"`) || !strings.Contains(err.Error(), "css/styles.css") {
		t.Errorf("l'erreur ne nomme pas la règle fautive : %v", err)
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
		"gzip;q=invalide": true, "gzip;level=1;q=0": false, "gzip;q=0.5;x=y": true,
	}
	for header, want := range tests {
		if got := acceptsGzip(header); got != want {
			t.Errorf("acceptsGzip(%q) = %v, attendu %v", header, got, want)
		}
	}
}
