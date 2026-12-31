package layout

import (
	"bytes"
	"context"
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
