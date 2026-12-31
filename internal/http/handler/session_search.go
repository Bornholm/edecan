package handler

import (
	"net/http"
	"net/url"
	"path"
	"time"

	"edecan/internal/http/view/page"
	"edecan/internal/textsearch"
)

// snippetLength est la longueur, en caractères, de l'extrait montré sous un
// résultat : environ deux lignes du rail.
const snippetLength = 90

// openSession retourne l'identifiant de la session affichée à l'adresse
// pageURL ; toute autre page donne une valeur qui n'est celle d'aucune session.
func openSession(pageURL string) string {
	u, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	return path.Base(u.Path)
}

// SearchSessions retourne la liste du rail restreinte aux sessions répondant à
// la recherche q, ou la liste entière si q est vide.
func (h *Handlers) SearchSessions(w http.ResponseWriter, r *http.Request) {
	slug, user, ctx := r.PathValue("slug"), currentUser(r), r.Context()
	// La session ouverte, à repérer dans la liste, se lit dans l'adresse de la
	// page : elle change sans que le champ de recherche soit recomposé.
	active := openSession(r.Header.Get("HX-Current-URL"))

	project, _, err := h.projectAndRole(ctx, slug, user)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	words := textsearch.Words(r.FormValue("q"))
	if len(words) == 0 {
		sessions, err := h.ChatService.ListSessions(ctx, project.ID, user.ID)
		if err != nil {
			writeServiceError(w, r, err)
			return
		}
		render(w, r, page.SessionList(slug, buildSessionEntries(ctx, sessions, active)))
		return
	}

	matches, more, err := h.ChatService.SearchSessions(ctx, project.ID, user.ID, words)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	now := time.Now()
	entries := make([]page.SessionEntry, 0, len(matches))
	for _, m := range matches {
		entry := buildSessionEntry(ctx, now, &m.Session, active)
		entry.Highlight = textsearch.Highlight(entry.Title, words)
		entry.Snippet = textsearch.Snippet(m.Message, words, snippetLength)
		entries = append(entries, entry)
	}
	render(w, r, page.SessionResults(slug, entries, more))
}
