package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"

	"edecan/internal/core/model"
	"edecan/internal/core/service"
	"edecan/internal/http/view/component"
	"edecan/internal/http/view/page"
	"edecan/internal/i18n"
)

// maxChatUploadSize borne la taille totale d'un envoi de message avec pièces
// jointes. Distincte de la borne des tickets (cf. maxAttachmentUploadSize) :
// elle s'applique à la requête entière, plusieurs fichiers pouvant accompagner
// un même message.
const maxChatUploadSize = 25 << 20 // 25 Mio

// maxChatUploadFiles borne le nombre de fichiers d'un seul message. Sans
// plafond, un envoi unique pourrait ouvrir des centaines de fichiers et autant
// d'écritures dans le magasin.
const maxChatUploadFiles = 10

var errTooManyFiles = errors.New("trop de pièces jointes")

func attachLimits(ctx context.Context) page.AttachLimits {
	return page.AttachLimits{
		Files: maxChatUploadFiles,
		// Le reste de la requête (texte, séparateurs) compte aussi dans la borne.
		Bytes:    maxChatUploadSize - 256<<10,
		TooMany:  i18n.T(ctx, "chat.too_many_files", "Max", maxChatUploadFiles),
		TooLarge: i18n.T(ctx, "chat.upload_too_large", "Max", model.HumanSize(maxChatUploadSize)),
	}
}

// formAttachments lit les fichiers du champ « attachments » d'un envoi de
// message. Le cleanup retourné ferme les fichiers ouverts : ils sont lus plus
// tard, au moment du stockage, donc ne peuvent pas être refermés ici.
//
// Une requête sans partie multipart n'est pas une erreur — le composer n'envoie
// en multipart que lorsque les pièces jointes sont disponibles.
func (h *Handlers) formAttachments(w http.ResponseWriter, r *http.Request) ([]service.NewAttachment, func(), error) {
	noop := func() {}

	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		return nil, noop, nil
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxChatUploadSize)
	if err := r.ParseMultipartForm(maxChatUploadSize); err != nil {
		return nil, noop, err
	}
	if r.MultipartForm == nil {
		return nil, noop, nil
	}

	headers := r.MultipartForm.File["attachments"]
	if len(headers) > maxChatUploadFiles {
		return nil, noop, errTooManyFiles
	}

	files := make([]service.NewAttachment, 0, len(headers))
	opened := make([]io.Closer, 0, len(headers))
	cleanup := func() {
		for _, c := range opened {
			c.Close()
		}
	}

	for _, fh := range headers {
		file, err := fh.Open()
		if err != nil {
			h.Logger.ErrorContext(r.Context(), "ouverture d'une pièce jointe de message", "filename", fh.Filename, "error", err)
			continue
		}
		opened = append(opened, file)
		files = append(files, service.NewAttachment{
			Filename: fh.Filename,
			MimeType: uploadMimeType(fh),
			Content:  file,
		})
	}
	return files, cleanup, nil
}

// uploadMimeType retient le type déclaré par le navigateur, en repli sur
// l'extension du nom de fichier. Le type sert à décider ce que l'agent peut
// faire du fichier et comment le servir ; il n'est jamais une garantie sur le
// contenu — la route de téléchargement pose donc nosniff et un Content-Type
// neutre pour tout ce qui n'est pas une image (cf. ChatAttachmentHandler).
func uploadMimeType(fh *multipart.FileHeader) string {
	if declared := strings.TrimSpace(fh.Header.Get("Content-Type")); declared != "" {
		return declared
	}
	if byExt := mime.TypeByExtension(filepath.Ext(fh.Filename)); byExt != "" {
		return byExt
	}
	return "application/octet-stream"
}

// attachmentChips projette des pièces jointes en éléments d'affichage.
func attachmentChips(atts []model.MessageAttachment) []component.AttachmentChip {
	chips := make([]component.AttachmentChip, 0, len(atts))
	for _, a := range atts {
		chips = append(chips, component.AttachmentChip{
			Name:    a.Filename,
			Href:    a.URL(),
			Size:    model.HumanSize(a.Size),
			IsImage: a.IsImage(),
		})
	}
	return chips
}

// ChatAttachmentHandler sert un fichier joint par l'utilisateur à l'un de ses
// messages.
//
// Comme la route des médias d'outils, elle est déclarée hors de RequireAuth
// sans être publique : le service n'ouvre le fichier qu'au propriétaire de la
// session ou, si la conversation est partagée, à quiconque dispose du lien —
// c'est ce qui permet à une même URL de valoir dans les deux vues.
func (h *Handlers) ChatAttachmentHandler(w http.ResponseWriter, r *http.Request) {
	ref := model.AttachmentRef(r.PathValue("ref"))
	ctx := r.Context()

	if h.AttachmentService == nil {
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

	content, a, err := h.AttachmentService.Open(ctx, ref, viewer)
	if err != nil {
		writeServiceError(w, r, err)
		return
	}
	defer content.Close()

	// Le type MIME provient du client qui a téléversé : il n'est pas une preuve
	// du contenu. Seules les images sont servies sous leur type déclaré, pour
	// pouvoir s'afficher dans la conversation ; tout le reste part en type
	// neutre et en pièce jointe, de sorte qu'un fichier téléversé comme « image »
	// mais contenant du HTML ne puisse jamais s'exécuter dans notre origine.
	disposition := "attachment"
	contentType := "application/octet-stream"
	if a.IsImage() {
		disposition = "inline"
		contentType = a.MimeType
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("%s; filename=%q", disposition, a.Filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'")
	w.Header().Set("Cache-Control", "private, max-age=3600")

	if _, err := io.Copy(w, content); err != nil {
		// La réponse est déjà partiellement écrite : on ne peut plus changer de
		// code de statut, seulement journaliser.
		h.Logger.WarnContext(ctx, "écriture d'une pièce jointe interrompue", "ref", ref, "error", err)
	}
}
