package handler

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/service"
	"edecan/internal/http/view/page"
	"edecan/internal/i18n"
)

// titleTimeout borne la rédaction d'un titre : passé ce délai, la conversation
// garde le début de sa première question pour titre, et une nouvelle tentative
// aura lieu à la prochaine réponse ou à la prochaine ouverture.
const titleTimeout = 60 * time.Second

// titledSession retourne la session désignée par la requête, si l'utilisateur en
// est le propriétaire et est toujours membre de son projet, qui doit être celui
// de l'adresse. Sinon, elle répond elle-même et retourne false.
func (h *Handlers) titledSession(w http.ResponseWriter, r *http.Request) (model.SessionID, bool) {
	ctx, user := r.Context(), currentUser(r)
	project, _, err := h.projectAndRole(ctx, r.PathValue("slug"), user)
	if err != nil {
		writeServiceError(w, r, err)
		return 0, false
	}
	sessionID, err := parseSessionID(r.PathValue("sessionID"))
	if err != nil {
		http.NotFound(w, r)
		return 0, false
	}
	sess, err := h.ChatService.GetSession(ctx, sessionID, user.ID)
	if err != nil {
		writeServiceError(w, r, err)
		return 0, false
	}
	if sess.ProjectID != project.ID {
		http.NotFound(w, r)
		return 0, false
	}
	return sessionID, true
}

// AutoTitle fait rédiger le titre d'une session qui n'en a pas, puis met à jour
// la page. Appelée par la page elle-même, une fois une réponse affichée : la
// réponse n'attend donc jamais son titre.
//
// Ne rien pouvoir proposer n'est pas une erreur pour l'utilisateur, qui n'a
// rien demandé : l'échec est journalisé et la page reste telle quelle (204).
func (h *Handlers) AutoTitle(w http.ResponseWriter, r *http.Request) {
	slug, sessionIDStr := r.PathValue("slug"), r.PathValue("sessionID")
	sessionID, ok := h.titledSession(w, r)
	if !ok {
		return
	}
	// Changer de conversation annule la requête, pas la rédaction : le titre
	// sera là au prochain affichage de la liste.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), titleTimeout)
	defer cancel()

	title, err := h.ChatService.EnsureTitle(ctx, sessionID, currentUser(r).ID)
	switch {
	case errors.Is(err, service.ErrNotFound), errors.Is(err, service.ErrForbidden):
		writeServiceError(w, r, err)
		return
	case err != nil:
		h.Logger.WarnContext(ctx, "titre automatique non généré", "session_id", sessionID, "error", err)
		w.WriteHeader(http.StatusNoContent)
		return
	case title == "":
		w.WriteHeader(http.StatusNoContent)
		return
	}
	render(w, r, page.SessionAutoTitled(slug, sessionIDStr, title))
}

// RenameSessionForm remplace le titre affiché en tête de conversation par sa
// zone de saisie.
func (h *Handlers) RenameSessionForm(w http.ResponseWriter, r *http.Request) {
	h.renderTitle(w, r, true)
}

// SessionTitle réaffiche le titre — sert l'abandon d'un renommage.
func (h *Handlers) SessionTitle(w http.ResponseWriter, r *http.Request) {
	h.renderTitle(w, r, false)
}

func (h *Handlers) renderTitle(w http.ResponseWriter, r *http.Request, edit bool) {
	slug, sessionIDStr := r.PathValue("slug"), r.PathValue("sessionID")
	sessionID, ok := h.titledSession(w, r)
	if !ok {
		return
	}
	title, excerpt, err := h.ChatService.SessionTitle(r.Context(), sessionID, currentUser(r).ID)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if edit {
		render(w, r, page.SessionTitleEditor(slug, sessionIDStr, title, excerpt))
		return
	}
	render(w, r, page.SessionTitle(slug, sessionIDStr, cmp.Or(title, excerpt)))
}

// RenameSession enregistre le titre saisi par l'utilisateur.
func (h *Handlers) RenameSession(w http.ResponseWriter, r *http.Request) {
	slug, sessionIDStr := r.PathValue("slug"), r.PathValue("sessionID")
	ctx := r.Context()

	sessionID, ok := h.titledSession(w, r)
	if !ok {
		return
	}
	title, err := h.ChatService.RenameSession(ctx, sessionID, currentUser(r).ID, r.FormValue("title"))
	if errors.Is(err, service.ErrEmptyTitle) {
		http.Error(w, i18n.T(ctx, "chat.rename_empty"), http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	render(w, r, page.SessionRenamed(slug, sessionIDStr, title))
}
