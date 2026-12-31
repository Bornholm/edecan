package github

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Au delà d'une page, les derniers commentaires sont les plus récents : les
// perdre masquerait justement la réponse attendue.
func TestPagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case strings.HasSuffix(r.URL.Path, "/comments") || strings.HasSuffix(r.URL.Path, "/issues"):
			if strings.HasSuffix(r.URL.Path, "/issues") && (q.Get("state") != "all" || q.Get("since") != "2026-01-02T03:04:05Z") {
				t.Errorf("requête = %s", r.URL)
			}
			n := map[string]int{"1": 100, "2": 3}[q.Get("page")]
			items := make([]string, n)
			for i := range items {
				items[i] = fmt.Sprintf(`{"id":%s%03d,"number":%s%03d}`, q.Get("page"), i, q.Get("page"), i)
			}
			fmt.Fprintf(w, "[%s]", strings.Join(items, ","))
		default:
			fmt.Fprint(w, `{"number":1,"state":"open"}`)
		}
	}))
	defer srv.Close()
	b := New(Config{BaseURL: srv.URL, Owner: "o", Repo: "r"})

	ticket, err := b.Get(context.Background(), "1")
	if err != nil || len(ticket.Comments) != 103 || ticket.Comments[102].ID != "2002" {
		t.Fatalf("commentaires = %d, erreur = %v", len(ticket.Comments), err)
	}
	refs, err := b.ListUpdatedSince(context.Background(), time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil || len(refs) != 103 || refs[102] != "2002" {
		t.Fatalf("références = %d, erreur = %v", len(refs), err)
	}
}
