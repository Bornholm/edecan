package gitea

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// L'instance plafonne ici la page à deux éléments, quoi qu'on lui demande.
func TestListUpdatedSince(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != "all" || q.Get("type") != "issues" || q.Get("since") != "2026-01-02T03:04:05Z" {
			t.Errorf("requête = %s", r.URL)
		}
		fmt.Fprint(w, map[string]string{"1": `[{"number":9},{"number":7}]`, "2": `[{"number":3}]`, "3": `[]`}[q.Get("page")])
	}))
	defer srv.Close()

	refs, err := New(Config{BaseURL: srv.URL, Owner: "o", Repo: "r"}).ListUpdatedSince(context.Background(), time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil || fmt.Sprint(refs) != "[9 7 3]" {
		t.Fatalf("références = %v, erreur = %v", refs, err)
	}
}
