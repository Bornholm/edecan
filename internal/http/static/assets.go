package static

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Prefix est le chemin sous lequel les assets sont servis.
const Prefix = "/static/"

// stylesheet est la feuille de styles d'entrée : ses `@import` sont résolus au
// démarrage pour n'en faire qu'un seul fichier. Laissés au navigateur, ils
// coûteraient un aller-retour réseau de plus avant le premier affichage, la
// liste des feuilles n'étant connue qu'une fois celle-ci téléchargée.
const stylesheet = "css/styles.css"

// asset est un fichier prêt à être servi. gzipped est nil quand la compression
// n'apporte rien (polices woff2, déjà compressées).
type asset struct {
	contentType string
	version     string
	raw         []byte
	gzipped     []byte
}

// assets est construit une fois au démarrage, à partir de fichiers embarqués :
// une erreur ici est un défaut de compilation du binaire, pas une condition
// d'exécution — d'où la panique plutôt qu'une erreur à propager.
var assets = mustLoad(files)

func mustLoad(fsys fs.FS) map[string]*asset {
	loaded, err := load(fsys)
	if err != nil {
		panic(fmt.Sprintf("assets statiques: %v", err))
	}
	return loaded
}

func load(fsys fs.FS) (map[string]*asset, error) {
	loaded := map[string]*asset{}
	err := fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		loaded[name], err = newAsset(name, raw)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("lecture: %w", err)
	}

	css, err := bundle(stylesheet, loaded)
	if err != nil {
		return nil, err
	}
	loaded[stylesheet], err = newAsset(stylesheet, css)
	if err != nil {
		return nil, err
	}
	return loaded, nil
}

func newAsset(name string, raw []byte) (*asset, error) {
	sum := sha256.Sum256(raw)
	a := &asset{
		contentType: contentType(name),
		version:     hex.EncodeToString(sum[:8]),
		raw:         raw,
	}

	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, fmt.Errorf("compression de %s: %w", name, err)
	}
	if _, err := zw.Write(raw); err != nil {
		return nil, fmt.Errorf("compression de %s: %w", name, err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("compression de %s: %w", name, err)
	}
	// En deçà de 10 % de gain, la décompression côté navigateur ne se justifie
	// pas.
	if buf.Len() < len(raw)*9/10 {
		a.gzipped = buf.Bytes()
	}
	return a, nil
}

// contentType ne s'en remet pas à la seule table du système : elle varie d'une
// image de conteneur à l'autre, et un type absent ferait refuser une police ou
// une feuille de styles par le navigateur.
func contentType(name string) string {
	switch path.Ext(name) {
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".woff2":
		return "font/woff2"
	case ".txt":
		return "text/plain; charset=utf-8"
	}
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

var importRule = regexp.MustCompile(`(?m)^@import\s+'\./([^']+)';[ \t]*\n?`)

// bundle remplace les `@import './…'` de la feuille name par le contenu des
// feuilles visées. Une seule profondeur est admise : un `@import` dans une
// feuille importée se retrouverait au milieu du résultat, où le navigateur
// l'ignorerait en silence.
//
// Les feuilles assemblées ne sont plus servies seules : leurs `url()` relatives
// n'y sont pas versionnées, et rien ne doit s'y référer.
func bundle(name string, loaded map[string]*asset) ([]byte, error) {
	entry, err := versionURLs(name, loaded)
	if err != nil {
		return nil, err
	}
	var failure error
	var imported []string
	out := importRule.ReplaceAllFunc(entry, func(rule []byte) []byte {
		target := path.Join(path.Dir(name), string(importRule.FindSubmatch(rule)[1]))
		content, err := versionURLs(target, loaded)
		if err != nil {
			failure = err
			return nil
		}
		imported = append(imported, target)
		return append(content, '\n')
	})
	if failure != nil {
		return nil, failure
	}
	if bytes.Contains(out, []byte("@import")) {
		return nil, fmt.Errorf("%s: @import non résolu après assemblage", name)
	}
	for _, target := range imported {
		delete(loaded, target)
	}
	return out, nil
}

var (
	cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssURL     = regexp.MustCompile(`(?i)url\(\s*['"]?([^'")\s]+)['"]?\s*\)`)
	// externalURL reconnaît ce qui ne désigne pas un fichier embarqué : adresse
	// absolue, `data:`, référence interne à un SVG.
	externalURL = regexp.MustCompile(`^(/|#|[a-zA-Z][a-zA-Z0-9+.-]*:)`)
)

// versionURLs retourne la feuille name sans ses commentaires — une `url()` citée
// dans l'un d'eux n'a pas à exister —, ses `url()` relatives remplacées par
// l'adresse publique et versionnée du fichier visé. Elles sont relatives à cette
// feuille, dont le contenu va être déplacé dans une autre ; et sans version,
// chaque page revaliderait le fichier auprès du serveur.
func versionURLs(name string, loaded map[string]*asset) ([]byte, error) {
	sheet, ok := loaded[name]
	if !ok {
		return nil, fmt.Errorf("feuille de styles %s introuvable", name)
	}
	var failure error
	out := cssURL.ReplaceAllFunc(cssComment.ReplaceAll(sheet.raw, nil), func(match []byte) []byte {
		ref := string(cssURL.FindSubmatch(match)[1])
		if externalURL.MatchString(ref) {
			return match
		}
		// Un fragment désigne une partie du fichier : symbole d'un SVG.
		file, fragment, _ := strings.Cut(ref, "#")
		if fragment != "" {
			fragment = "#" + fragment
		}
		target := path.Join(path.Dir(name), file)
		a, ok := loaded[target]
		if !ok {
			failure = fmt.Errorf("%s: fichier %s introuvable", name, target)
			return match
		}
		return []byte("url('" + a.url(target) + fragment + "')")
	})
	return out, failure
}

func (a *asset) url(name string) string { return Prefix + name + "?v=" + a.version }

// URL retourne l'adresse publique de l'asset name (ex. "css/styles.css"),
// suffixée de l'empreinte de son contenu : elle change avec lui, ce qui permet
// de la mettre en cache sans limite de durée. Un nom inconnu est un défaut du
// gabarit, que la panique rend visible au premier rendu.
func URL(name string) string {
	a, ok := assets[name]
	if !ok {
		panic(fmt.Sprintf("asset statique inconnu: %q", name))
	}
	return a.url(name)
}

// Handler sert les assets sous Prefix.
//
// Une requête portant la version courante est cachable sans limite. Sans
// version, ou avec une version périmée (page rendue avant une mise à jour), le
// navigateur doit revalider : l'ETag lui évite alors de retélécharger un
// contenu identique. Les fichiers embarqués n'ayant pas de date de
// modification, http.FileServerFS n'émettrait, lui, aucun validateur — d'où un
// retéléchargement complet à chaque page.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := assets[strings.TrimPrefix(r.URL.Path, Prefix)]
		if !ok {
			http.NotFound(w, r)
			return
		}

		h := w.Header()
		h.Set("Content-Type", a.contentType)
		if r.URL.Query().Get("v") == a.version {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}

		body, etag := a.raw, a.version
		if a.gzipped != nil {
			h.Set("Vary", "Accept-Encoding")
			if acceptsGzip(r.Header.Get("Accept-Encoding")) {
				h.Set("Content-Encoding", "gzip")
				body, etag = a.gzipped, a.version+"-gzip"
			}
		}
		h.Set("ETag", `"`+etag+`"`)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
	})
}

// acceptsGzip indique si l'en-tête Accept-Encoding admet gzip, y compris son
// refus explicite (`gzip;q=0`), qui prime sur un éventuel joker.
func acceptsGzip(header string) bool {
	wildcard := false
	for _, part := range strings.Split(header, ",") {
		coding, params, _ := strings.Cut(part, ";")
		switch strings.ToLower(strings.TrimSpace(coding)) {
		case "gzip":
			return !refused(params)
		case "*":
			wildcard = !refused(params)
		}
	}
	return wildcard
}

// refused indique si les paramètres d'un encodage portent un poids nul. Un poids
// illisible n'est pas un refus : le défaut, 1, s'applique.
func refused(params string) bool {
	for _, param := range strings.Split(params, ";") {
		key, value, _ := strings.Cut(param, "=")
		if !strings.EqualFold(strings.TrimSpace(key), "q") {
			continue
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return err == nil && q <= 0
	}
	return false
}
