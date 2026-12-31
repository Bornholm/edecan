package layout

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path"
	"regexp"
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

// Le test précédent ne rend que Base : celui-ci couvre les autres gabarits.
func TestTemplatesUseStaticURL(t *testing.T) {
	views := os.DirFS("..")
	err := fs.WalkDir(views, ".", func(name string, _ fs.DirEntry, err error) error {
		if err != nil || path.Ext(name) != ".templ" {
			return err
		}
		src, err := fs.ReadFile(views, name)
		if bytes.Contains(src, []byte(`"/static/`)) {
			t.Errorf("%s : asset référencé sans static.URL", name)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
