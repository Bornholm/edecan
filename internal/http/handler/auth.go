package handler

import (
	"errors"
	"net/http"

	"edecan/internal/auth"
	"edecan/internal/core/service"
	"edecan/internal/http/view/page"
	"edecan/internal/i18n"
)

// LoginPage affiche le choix de fournisseur d'identité OIDC
// (SPEC §Authentification, point 1), et le formulaire de lien magique s'il
// est activé.
func (h *Handlers) LoginPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	props := page.LoginProps{IdPs: h.Registry.AuthManager.IdPs()}
	if e := r.URL.Query().Get("error"); e != "" {
		props.Error = i18n.T(ctx, "login.error_generic")
	}
	if h.MagicLinkService != nil {
		props.MagicLinkLabel = h.magicLinkLabel(ctx)
		// Message volontairement conditionnel (« si ») : la page ne doit pas
		// révéler si l'adresse saisie correspond à un compte
		// (cf. service.MagicLinkService.RequestLink).
		if r.URL.Query().Get("magic_link") == "sent" {
			props.Notice = i18n.T(ctx, "login.magic_link_sent")
		}
	}
	render(w, r, page.Login(props))
}

// RequestMagicLink émet un lien de connexion pour l'adresse saisie, si elle
// correspond à un projet. La réponse est identique dans tous les cas, pour ne
// pas transformer ce formulaire en oracle d'existence de compte.
func (h *Handlers) RequestMagicLink(w http.ResponseWriter, r *http.Request) {
	if h.MagicLinkService == nil {
		http.NotFound(w, r)
		return
	}

	if err := h.MagicLinkService.RequestLink(r.Context(), r.FormValue("email"), i18n.Lang(r.Context())); err != nil {
		h.Logger.ErrorContext(r.Context(), "demande de lien de connexion", "error", err)
		http.Redirect(w, r, "/login?error=1", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/login?magic_link=sent", http.StatusSeeOther)
}

// MagicLinkCallback échange le jeton reçu par courriel contre une session.
func (h *Handlers) MagicLinkCallback(w http.ResponseWriter, r *http.Request) {
	if h.MagicLinkService == nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()

	email, err := h.MagicLinkService.Consume(ctx, r.URL.Query().Get("token"))
	if err != nil {
		if !errors.Is(err, service.ErrInvalidMagicLink) {
			h.Logger.ErrorContext(ctx, "consommation du lien de connexion", "error", err)
		}
		http.Redirect(w, r, "/login?error=1", http.StatusSeeOther)
		return
	}

	// L'adresse fait office de sujet stable : c'est la seule identité connue
	// de cette voie d'authentification, et c'est déjà elle qui porte
	// l'appartenance aux projets.
	user, err := h.AuthService.ResolveOrCreateUser(ctx, service.MagicLinkIdPName, email, email, email)
	if err != nil {
		h.Logger.ErrorContext(ctx, "résolution de l'utilisateur", "error", err)
		http.Redirect(w, r, "/login?error=1", http.StatusSeeOther)
		return
	}

	h.SessionStore.IssueSession(w, user.ID)
	http.Redirect(w, r, h.pathAfterLogin(w, r), http.StatusSeeOther)
}

// StartAuth redirige vers l'IdP demandé, avec un état CSRF posé en cookie
// (PLAN.md §Phase 6).
func (h *Handlers) StartAuth(w http.ResponseWriter, r *http.Request) {
	idpName := r.PathValue("idp")

	state, err := auth.SetOAuthState(w, h.Secure)
	if err != nil {
		h.Logger.ErrorContext(r.Context(), "génération de l'état OAuth", "error", err)
		http.Error(w, i18n.T(r.Context(), "common.internal_error"), http.StatusInternalServerError)
		return
	}

	authURL, err := h.Registry.AuthManager.AuthCodeURL(idpName, state)
	if err != nil {
		http.Redirect(w, r, "/login?error=1", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, authURL, http.StatusSeeOther)
}

// Callback échange le code d'autorisation, réconcilie l'identité locale et
// pose le cookie de session (SPEC §Authentification, point 1).
func (h *Handlers) Callback(w http.ResponseWriter, r *http.Request) {
	idpName := r.PathValue("idp")
	ctx := r.Context()

	if err := auth.ConsumeOAuthState(r, w, h.Secure, r.URL.Query().Get("state")); err != nil {
		http.Redirect(w, r, "/login?error=1", http.StatusSeeOther)
		return
	}

	code := r.URL.Query().Get("code")
	if code == "" {
		http.Redirect(w, r, "/login?error=1", http.StatusSeeOther)
		return
	}

	identity, err := h.Registry.AuthManager.Exchange(ctx, idpName, code)
	if err != nil {
		h.Logger.ErrorContext(ctx, "échange OIDC", "idp", idpName, "error", err)
		http.Redirect(w, r, "/login?error=1", http.StatusSeeOther)
		return
	}

	user, err := h.AuthService.ResolveOrCreateUser(ctx, identity.IdPName, identity.Subject, identity.Email, identity.DisplayName)
	if err != nil {
		h.Logger.ErrorContext(ctx, "résolution de l'utilisateur", "error", err)
		http.Redirect(w, r, "/login?error=1", http.StatusSeeOther)
		return
	}

	h.SessionStore.IssueSession(w, user.ID)
	http.Redirect(w, r, h.pathAfterLogin(w, r), http.StatusSeeOther)
}

// Logout supprime le cookie de session.
func (h *Handlers) Logout(w http.ResponseWriter, r *http.Request) {
	h.SessionStore.ClearSession(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
