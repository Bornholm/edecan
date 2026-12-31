package layout

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

// Un asset référencé sans version serait revalidé à chaque page, sans que rien
// d'autre ne le signale : toute référence doit passer par static.URL.
func TestBaseReferencesVersionedAssets(t *testing.T) {
	var html bytes.Buffer
	if err := Base("Titre").Render(templ.WithChildren(context.Background(), templ.NopComponent), &html); err != nil {
		t.Fatal(err)
	}
	refs := regexp.MustCompile(`"(/static/[^"]*)"`).FindAllStringSubmatch(html.String(), -1)
	if len(refs) == 0 {
		t.Fatal("aucun asset référencé")
	}
	for _, ref := range refs {
		if !regexp.MustCompile(`\?v=[0-9a-f]+$`).MatchString(ref[1]) {
			t.Errorf("asset non versionné : %s", ref[1])
		}
	}
}

// Le test précédent ne rend que Base : celui-ci couvre les autres gabarits et le
// code Go de la couche HTTP, hors du paquet static qui construit ces adresses.
func TestTemplatesUseStaticURL(t *testing.T) {
	literal := regexp.MustCompile("[\"'`(]/static/")
	sources := os.DirFS("../..")
	err := fs.WalkDir(sources, ".", func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "static" {
			return fs.SkipDir
		}
		if ext := path.Ext(name); ext != ".templ" && ext != ".go" || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		src, err := fs.ReadFile(sources, name)
		if literal.Match(src) {
			t.Errorf("%s : asset référencé sans static.URL", name)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
