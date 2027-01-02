package handler

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"edecan/internal/core/model"
	"edecan/internal/core/service"
	"edecan/internal/http/view/page"
	"edecan/internal/i18n"
)

// reportCookieName retient, le temps d'une connexion, le jeton du signalement
// demandé.
const reportCookieName = "edecan_report"

// maxReportFormBytes borne le formulaire de signalement : un commentaire de
// longueur maximale tient dessous même si chaque caractère y est encodé (%XX).
const maxReportFormBytes = 128 << 10

// reportedSession retourne la session à signaler, si elle relève du projet de la
// route et que l'utilisateur en est toujours membre. Sinon elle répond et
// retourne false.
func (h *Handlers) reportedSession(w http.ResponseWriter, r *http.Request) (model.SessionID, bool) {
	sessionID, err := parseSessionID(r.PathValue("sessionID"))
	if err != nil {
		http.NotFound(w, r)
		return 0, false
	}
	user := currentUser(r)
	project, _, err := h.projectAndRole(r.Context(), r.PathValue("slug"), user)
	if err != nil {
		writeServiceError(w, r, err)
		return 0, false
	}
	sess, err := h.ChatService.GetSession(r.Context(), sessionID, user.ID)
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

// ReportForm ouvre la fenêtre « Signaler un dysfonctionnement ».
func (h *Handlers) ReportForm(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.reportedSession(w, r); !ok {
		return
	}
	render(w, r, page.ReportModal(reportProps(r)))
}

// SubmitReport enregistre le signalement et prévient les administrateurs. Une
// erreur est rendue dans la fenêtre, commentaire conservé.
func (h *Handlers) SubmitReport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sessionID, ok := h.reportedSession(w, r)
	if !ok {
		return
	}

	props := reportProps(r)
	// Au-delà de la borne, la valeur lue est vide, donc refusée comme telle.
	r.Body = http.MaxBytesReader(w, r.Body, maxReportFormBytes)
	props.Comment = r.FormValue("comment")
	err := h.ReportService.Create(ctx, sessionID, currentUser(r), props.Comment)
	switch {
	case err == nil:
		props.Sent = true
	case errors.Is(err, service.ErrInvalidReportComment):
		props.Error = i18n.T(ctx, "report.error_comment", "Max", model.MaxReportCommentLength)
	case errors.Is(err, service.ErrReportNotSent):
		props.Error = i18n.T(ctx, "report.error_send")
	default:
		writeServiceError(w, r, err)
		return
	}
	render(w, r, page.ReportModal(props))
}

func reportProps(r *http.Request) page.ReportModalProps {
	return page.ReportModalProps{
		Action:    "/projects/" + r.PathValue("slug") + "/chat/" + r.PathValue("sessionID") + "/report",
		MaxLength: model.MaxReportCommentLength,
	}
}

// DownloadReport sert la conversation signalée à un administrateur. Sans session,
// il le fait se connecter, puis le ramène ici (cf. pathAfterLogin).
func (h *Handlers) DownloadReport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token := r.PathValue("token")

	user, err := h.SessionStore.UserFromRequest(r)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	if user == nil {
		h.setReportCookie(w, token, 900)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	report, err := h.ReportService.Get(ctx, token, user)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// Au retour de la connexion, un téléchargement direct laisserait à l'écran la
	// page du fournisseur d'identité.
	if r.URL.Query().Has("confirm") {
		render(w, r, page.ReportReady("/reports/"+url.PathEscape(token)))
		return
	}

	h.Logger.InfoContext(ctx, "téléchargement d'une conversation signalée", "session", report.SessionID, "user", user.ID)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="conversation-%d.json"`, report.SessionID))
	_, _ = w.Write(report.Content)
}

// pathAfterLogin retourne la page à ouvrir une fois connecté : le signalement
// demandé avant la connexion, sinon l'accueil. Seul le jeton est retenu, jamais
// une adresse : rien ne permet donc de rediriger vers un autre site.
func (h *Handlers) pathAfterLogin(w http.ResponseWriter, r *http.Request) string {
	cookie, err := r.Cookie(reportCookieName)
	if err != nil || cookie.Value == "" {
		return "/"
	}
	h.setReportCookie(w, "", -1)
	return "/reports/" + url.PathEscape(cookie.Value) + "?confirm"
}

func (h *Handlers) setReportCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     reportCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.Secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}
