// Package handler câble les services métier aux requêtes HTTP : pages HTML
// (templ) et fragments HTMX. L'autorisation par projet/rôle est déjà
// appliquée par la couche service ; ce package se limite à l'extraction des
// paramètres de requête, au rendu et à la traduction des erreurs métier en
// codes HTTP (cf. PLAN.md §Phase 1, §Phase 6).
package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/hashicorp/golang-lru/v2/expirable"

	"edecan/internal/auth"
	"edecan/internal/core/model"
	"edecan/internal/core/service"
	"edecan/internal/http/view/component"
	"edecan/internal/http/view/layout"
	"edecan/internal/i18n"
	"edecan/internal/registry"
)

// Handlers regroupe les dépendances nécessaires aux handlers HTTP.
type Handlers struct {
	Registry        *registry.Registry
	SessionStore    *auth.CookieSessionStore
	Secure          bool
	AuthService     *service.AuthService
	ChatService     *service.ChatService
	TicketService   *service.TicketService
	HandoverService *service.HandoverService
	ShareService    *service.ShareService
	// ReportService est nil quand le signalement de conversation n'est pas activé
	// (reports.enabled) : ni bouton ni route n'existent alors.
	ReportService *service.ReportService
	// ChatMediaService sert les médias renvoyés par les outils MCP. Nil quand
	// aucun magasin de pièces jointes n'est configuré : la route média répond
	// alors 404, et l'agent ne conserve aucun média (cf. ChatMediaHandler).
	ChatMediaService *service.ChatMediaService
	// AttachmentService sert les fichiers joints par les utilisateurs à leurs
	// messages. Nil quand aucun magasin de pièces jointes n'est configuré : la
	// route correspondante répond alors 404 et le composer n'offre pas de
	// sélection de fichiers (cf. ChatAttachmentHandler).
	AttachmentService *service.AttachmentService
	// MagicLinkService est nil quand l'authentification par lien envoyé par
	// courriel n'est pas activée (magic_link.enabled) — les routes et le
	// formulaire correspondants sont alors inexistants.
	MagicLinkService *service.MagicLinkService
	// MagicLinkLabel est le libellé configuré du bouton d'envoi du lien
	// (magic_link.label), possiblement décliné par langue. Vide, le libellé
	// traduit s'applique (cf. magicLinkLabel).
	MagicLinkLabel i18n.Localized
	Logger         *slog.Logger
	// BaseURL est l'URL publique absolue du service (cfg.Server.BaseURL), sans
	// slash final — utilisée pour composer les liens de partage
	// (cf. ShareCreateHandler).
	BaseURL string
	// TicketCardsCache met en cache, avec TTL, le calcul coûteux des cartes
	// de ticket (un appel backend par ticket) — cf. ticketCards et
	// NewTicketCardsCache. À construire une seule fois pour tout le
	// processus (cf. cmd/edecan/main.go).
	TicketCardsCache *expirable.LRU[ticketCardsCacheKey, []component.TicketCardProps]
	// StreamGenerationTimeout borne la durée totale d'un flux SSE de réponse
	// de l'agent, StreamHeartbeat l'intervalle des trames keep-alive émises
	// pendant les temps morts (cf. StreamReply, config.ServerConfig).
	StreamGenerationTimeout time.Duration
	StreamHeartbeat         time.Duration
	// generations indexe les générations en cours par session, pour que le
	// bouton « Arrêter » (requête distincte du flux SSE) puisse les
	// interrompre. Non exporté et utilisable à zéro : rien à câbler côté
	// main.go (cf. streamRegistry).
	generations streamRegistry
}

// render écrit un templ.Component dans la réponse HTTP.
func render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	if err := c.Render(r.Context(), w); err != nil {
		slog.ErrorContext(r.Context(), "rendu de la page", "error", err)
	}
}

// currentUser retourne l'utilisateur authentifié — RequireAuth garantit sa
// présence sur toute route protégée.
func currentUser(r *http.Request) *model.User {
	return auth.IdentityFromContext(r.Context())
}

// writeServiceError traduit les erreurs métier communes en réponse HTTP
// (SPEC §Sécurité : autorisation systématique côté serveur).
func writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
	ctx := r.Context()
	switch {
	case errors.Is(err, service.ErrNotFound):
		http.Error(w, i18n.T(ctx, "common.not_found"), http.StatusNotFound)
	case errors.Is(err, service.ErrForbidden):
		http.Error(w, i18n.T(ctx, "common.forbidden"), http.StatusForbidden)
	default:
		slog.ErrorContext(ctx, "erreur de traitement", "error", err)
		http.Error(w, i18n.T(ctx, "common.internal_error"), http.StatusInternalServerError)
	}
}

// projectAndRole résout le projet par son slug et le rôle de l'utilisateur
// courant. Retourne service.ErrNotFound si le projet est inconnu,
// service.ErrForbidden si l'utilisateur n'en est pas membre — un projet dont
// l'utilisateur n'est pas membre ne doit jamais être exposé (SPEC
// §Authentification, point 4).
func (h *Handlers) projectAndRole(ctx context.Context, slug string, user *model.User) (model.Project, model.Role, error) {
	project, ok := h.Registry.ProjectByID[model.ProjectID(slug)]
	if !ok {
		return model.Project{}, "", service.ErrNotFound
	}
	role, ok := auth.ResolveRole(project, user.Email)
	if !ok {
		return model.Project{}, "", service.ErrForbidden
	}
	return project, role, nil
}

// ticketProjectAndRole résout le projet et le rôle comme projectAndRole, mais
// échoue avec service.ErrNotFound si le projet est « chat-only » (aucun
// backend de tickets). Utilisé par toutes les routes tickets/handover : ces
// ressources ne doivent pas exister pour un projet sans backend, même si un
// utilisateur en devine l'URL.
func (h *Handlers) ticketProjectAndRole(ctx context.Context, slug string, user *model.User) (model.Project, model.Role, error) {
	project, role, err := h.projectAndRole(ctx, slug, user)
	if err != nil {
		return model.Project{}, "", err
	}
	if !project.HasTicketBackend() {
		return model.Project{}, "", service.ErrNotFound
	}
	return project, role, nil
}

// ticketsEnabled indique si le projet slug propose la gestion de tickets
// (backend configuré). Utilisé par les handlers handover, qui ne résolvent
// pas le projet via projectAndRole mais doivent malgré tout refuser un projet
// chat-only.
func (h *Handlers) ticketsEnabled(slug string) bool {
	project, ok := h.Registry.ProjectByID[model.ProjectID(slug)]
	return ok && project.HasTicketBackend()
}

// projectOptions liste les projets accessibles à user, pour le sélecteur de
// projet du rail (cf. layout.Shell) — il n'y a pas de page dédiée pour
// changer de projet. Chaque option pointe vers la page d'entrée du projet :
// son accueil s'il en a un pour cet utilisateur, ses sessions sinon.
func (h *Handlers) projectOptions(user *model.User) []layout.ProjectOption {
	accesses := h.Registry.ProjectsForEmail(user.Email)
	opts := make([]layout.ProjectOption, 0, len(accesses))
	for _, a := range accesses {
		opts = append(opts, layout.ProjectOption{
			Slug: string(a.Project.ID),
			Name: a.Project.Name,
			Href: h.projectEntryPath(a.Project, user),
		})
	}
	return opts
}

// homepageContent retourne le contenu Markdown de la page d'accueil du projet
// pour user, dans la langue de la requête : celui du projet complété des
// sections de ses personas (cf. model.Project.HomepageContent). Vide ⇒ le
// projet n'a pas de page d'accueil pour cet utilisateur.
func (h *Handlers) homepageContent(ctx context.Context, project model.Project, user *model.User) string {
	return project.HomepageContent(i18n.Lang(ctx), h.Registry.PersonasForEmail(project.ID, user.Email))
}

// hasHomepage indique si le projet a une page d'accueil pour user — alimente
// l'entrée « Accueil » du rail sur toutes les pages du projet.
func (h *Handlers) hasHomepage(project model.Project, user *model.User) bool {
	return project.HasHomepage(h.Registry.PersonasForEmail(project.ID, user.Email))
}

// projectEntryPath est le chemin d'entrée du projet pour user : son accueil
// quand il en a un (SPEC : la page d'accueil est servie par défaut), ses
// sessions de chat sinon.
func (h *Handlers) projectEntryPath(project model.Project, user *model.User) string {
	if h.hasHomepage(project, user) {
		return "/projects/" + string(project.ID) + "/home"
	}
	return "/projects/" + string(project.ID) + "/chat"
}

// magicLinkLabel retourne le libellé du bouton d'envoi du lien de connexion :
// celui de la configuration s'il est renseigné — l'exploitant qui le fixe
// choisit sa formulation, y compris sa langue —, sinon le libellé traduit.
func (h *Handlers) magicLinkLabel(ctx context.Context) string {
	if label := h.MagicLinkLabel.Resolve(ctx); label != "" {
		return label
	}
	return i18n.T(ctx, "login.magic_link_default")
}

// formatDateTime et formatTime rendent un instant selon le gabarit de date de
// la langue courante (clés format.datetime / format.time des catalogues) —
// une date au format « 02/01/2006 » n'a pas le même sens pour un lecteur
// anglophone.
func formatDateTime(ctx context.Context, t time.Time) string {
	return t.Local().Format(i18n.T(ctx, "format.datetime"))
}

func formatTime(ctx context.Context, t time.Time) string {
	return t.Local().Format(i18n.T(ctx, "format.time"))
}

// Périodes de regroupement des sessions, de la plus récente à la plus ancienne.
const (
	periodToday = "chat.group_today"
	periodWeek  = "chat.group_week"
	periodOlder = "chat.group_older"
)

// period range t dans une période relative à now, en jours calendaires de
// l'heure locale : une conversation de la veille au soir n'est pas
// « aujourd'hui », même à quelques heures d'écart.
func period(now, t time.Time) string {
	now, t = now.Local(), t.Local()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch {
	case !t.Before(today):
		return periodToday
	case !t.Before(today.AddDate(0, 0, -7)):
		return periodWeek
	default:
		return periodOlder
	}
}

// formatWhen rend une date aussi courte que sa période le permet : l'heure pour
// aujourd'hui, le jour de la semaine pour les sept derniers jours, la date au
// delà, avec l'année si ce n'est pas celle en cours. Les noms de mois et de
// jours viennent des catalogues, le paquet time ne les connaissant qu'en
// anglais.
func formatWhen(ctx context.Context, now, t time.Time) string {
	now, t = now.Local(), t.Local()
	key := "format.date"
	switch p := period(now, t); {
	case p == periodToday:
		return formatTime(ctx, t)
	case p == periodWeek:
		key = "format.day"
	case t.Year() != now.Year():
		key = "format.date_year"
	}
	return i18n.T(ctx, key,
		"Weekday", nth(i18n.T(ctx, "format.weekdays"), int(t.Weekday())),
		"Day", t.Day(),
		"Month", nth(i18n.T(ctx, "format.months"), int(t.Month())-1),
		"Year", t.Year(),
	)
}

// nth retourne le n-ième mot de list, ou une chaîne vide si le catalogue est
// incomplet.
func nth(list string, n int) string {
	words := strings.Fields(list)
	if n < 0 || n >= len(words) {
		return ""
	}
	return words[n]
}
