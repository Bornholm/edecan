package handler

import (
	"context"
	"net/http"

	"edecan/internal/core/model"
	"edecan/internal/core/service"
	"edecan/internal/http/view/page"
)

// defaultProjectSlug retourne le slug du projet sur lequel rediriger
// l'utilisateur : son dernier projet actif (session la plus récemment mise
// à jour, tous projets confondus) ou, à défaut, son premier projet
// accessible. Retourne "" si l'utilisateur n'appartient à aucun projet.
func (h *Handlers) defaultProjectSlug(ctx context.Context, user *model.User) (string, error) {
	accesses := h.Registry.ProjectsForEmail(user.Email)
	if len(accesses) == 0 {
		return "", nil
	}

	lastProjectID, ok, err := h.ChatService.LastVisitedProject(ctx, user.ID)
	if err != nil {
		return "", err
	}
	if ok {
		for _, a := range accesses {
			if a.Project.ID == lastProjectID {
				return string(a.Project.ID), nil
			}
		}
	}
	return string(accesses[0].Project.ID), nil
}

// Home redirige vers le dernier projet actif de l'utilisateur (ou son premier
// projet accessible) : sur sa page d'accueil s'il en a une, sur ses sessions
// sinon (cf. projectEntryPath).
func (h *Handlers) Home(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	ctx := r.Context()

	slug, err := h.defaultProjectSlug(ctx, user)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if slug == "" {
		render(w, r, page.NoProjectAccess(user.Email))
		return
	}

	project := h.Registry.ProjectByID[model.ProjectID(slug)]
	http.Redirect(w, r, h.projectEntryPath(project, user), http.StatusSeeOther)
}

// ProjectHome affiche la page d'accueil du projet : le contenu Markdown
// configuré (projet + personas correspondantes), rendu dans la langue de la
// requête. Un projet sans contenu d'accueil pour cet utilisateur n'a pas de
// page d'accueil du tout — 404, même si l'URL est devinée.
func (h *Handlers) ProjectHome(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	user := currentUser(r)
	ctx := r.Context()

	project, role, err := h.projectAndRole(ctx, slug, user)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}

	content := h.homepageContent(ctx, project, user)
	if content == "" {
		writeServiceError(w, r, service.ErrNotFound)
		return
	}

	// Un projet chat-only n'a pas de tickets : on n'appelle pas le backend.
	var activeTicketCount int
	if project.HasTicketBackend() {
		cards, err := h.ticketCards(ctx, slug, project, user, role, "")
		if err != nil {
			writeServiceError(w, r, err)
			return
		}
		activeTicketCount = countActiveTickets(cards)
	}

	render(w, r, page.Home(page.HomeProps{
		ProjectSlug:       slug,
		ProjectName:       project.Name,
		UserDisplayName:   user.DisplayName,
		UserRoleLabel:     userRoleLabel(ctx, role, project.Name),
		Projects:          h.projectOptions(user),
		Content:           content,
		HasTickets:        project.HasTicketBackend(),
		ActiveTicketCount: activeTicketCount,
	}))
}
