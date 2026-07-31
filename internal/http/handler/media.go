package handler

import (
	"io"
	"net/http"

	"edecan/internal/core/model"
)

// ChatMediaHandler sert une image (ou tout autre média) renvoyée par un outil
// MCP au cours d'une conversation, référencée dans la réponse de l'agent.
//
// La route est déclarée hors de RequireAuth, mais n'est pas publique pour
// autant : l'autorisation est vérifiée par le service, qui n'ouvre le média
// qu'au propriétaire de la session ou, si la conversation est partagée, à
// quiconque dispose du lien. C'est ce qui permet à une même URL de valoir dans
// la conversation privée comme dans sa vue publique — un média servi seulement
// aux utilisateurs authentifiés apparaîtrait cassé dans tout partage.
func (h *Handlers) ChatMediaHandler(w http.ResponseWriter, r *http.Request) {
	ref := model.MediaRef(r.PathValue("ref"))
	ctx := r.Context()

	if h.ChatMediaService == nil {
		http.NotFound(w, r)
		return
	}

	// Consultation possiblement anonyme (vue partagée) : l'absence de session
	// n'est pas une erreur, elle restreint simplement ce qui est visible.
	var viewer *model.User
	if h.SessionStore != nil {
		if user, err := h.SessionStore.UserFromRequest(r); err == nil {
			viewer = user
		}
	}

	content, mimeType, err := h.ChatMediaService.Open(ctx, ref, viewer)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	defer content.Close()

	// Le média est référencé par une balise <img> : il doit s'afficher, pas se
	// télécharger. nosniff empêche le navigateur de requalifier le contenu en
	// autre chose que le type déclaré (un fichier stocké comme image mais
	// interprété comme HTML serait un vecteur XSS).
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'")
	w.Header().Set("Cache-Control", "private, max-age=3600")

	if _, err := io.Copy(w, content); err != nil {
		// La réponse est déjà partiellement écrite : on ne peut plus changer
		// de code de statut, seulement journaliser.
		h.Logger.WarnContext(ctx, "écriture du média de chat interrompue", "ref", ref, "error", err)
	}
}
