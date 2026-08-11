package model

import (
	"fmt"
	"strings"
	"time"
)

// AttachmentRef est la référence publique d'une pièce jointe de conversation :
// opaque, non devinable, utilisable telle quelle comme segment d'URL (cf.
// route /chat/attachments/{ref}). Elle est produite par le port.AttachmentStore
// qui détient le contenu — edecán ne stocke jamais les octets en base.
type AttachmentRef string

// MessageAttachment est un fichier joint par l'utilisateur à l'un de ses
// messages. Il poursuit deux usages distincts, d'où les champs conservés :
//
//   - il est transmis à l'agent avec le message (image regardée par le modèle,
//     fichier texte inséré dans le contexte, ou à défaut simple mention de son
//     existence — cf. Kind) ;
//   - il suit la session jusqu'au ticket lorsque celle-ci est transformée
//     (cf. HandoverService.Submit), où Filename et Size redeviennent visibles.
//
// L'entité ne porte que les métadonnées et le lien référence ↔ message : c'est
// le message, via sa session, qui détermine qui peut y accéder.
type MessageAttachment struct {
	ID        MessageAttachmentID
	MessageID MessageID
	// SessionID duplique la session du message porteur. C'est une dénormalisation
	// assumée : elle permet de purger ou de collecter les pièces jointes d'une
	// session (suppression, handover) sans passer par la table des messages.
	SessionID SessionID
	Ref       AttachmentRef
	// Filename est le nom conservé par le magasin, déjà assaini
	// (cf. port.AttachmentStore.Save) — jamais le nom brut soumis par le client.
	Filename  string
	MimeType  string
	Size      int64
	CreatedAt time.Time
	// Data porte le contenu du fichier, chargé à la demande pour les seuls
	// usages qui en ont besoin (transmission au modèle). Nil partout ailleurs :
	// l'affichage d'une conversation ne lit que les métadonnées, les octets sont
	// servis en flux par une route dédiée.
	Data []byte
}

// URL est l'adresse à laquelle la pièce jointe est servie. Comme pour un média
// d'outil, elle ne dépend ni du projet ni de la session, ce qui la rend valable
// aussi bien dans la conversation authentifiée que dans sa vue publique
// partagée.
func (a MessageAttachment) URL() string {
	return "/chat/attachments/" + string(a.Ref)
}

// AttachmentKind classe une pièce jointe selon ce que l'agent peut en faire —
// c'est cette distinction, et non le type MIME brut, qui décide de la façon de
// la présenter au modèle.
type AttachmentKind int

const (
	// AttachmentKindImage : le modèle peut la regarder, elle lui est transmise
	// comme pièce jointe multimodale.
	AttachmentKindImage AttachmentKind = iota
	// AttachmentKindText : contenu lisible tel quel (journal, configuration,
	// trace d'erreur), inséré dans le texte du message — c'est le cas d'usage
	// courant d'un support technique.
	AttachmentKindText
	// AttachmentKindOpaque : ni image ni texte (archive, binaire, tableur). Seule
	// son existence est signalée au modèle ; le fichier suit malgré tout la
	// session jusqu'au ticket, où un humain pourra l'ouvrir.
	AttachmentKindOpaque
)

// textMimeTypes liste les types non préfixés « text/ » dont le contenu est
// néanmoins du texte exploitable par le modèle.
var textMimeTypes = map[string]bool{
	"application/json":       true,
	"application/xml":        true,
	"application/x-yaml":     true,
	"application/yaml":       true,
	"application/toml":       true,
	"application/javascript": true,
	"application/sql":        true,
}

// Kind classe la pièce jointe. Le type MIME est celui déclaré au téléversement,
// possiblement suffixé de paramètres (« text/plain; charset=utf-8 »).
func (a MessageAttachment) Kind() AttachmentKind {
	mimeType := strings.ToLower(strings.TrimSpace(a.MimeType))
	if base, _, found := strings.Cut(mimeType, ";"); found {
		mimeType = strings.TrimSpace(base)
	}

	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return AttachmentKindImage
	case strings.HasPrefix(mimeType, "text/"), textMimeTypes[mimeType]:
		return AttachmentKindText
	default:
		return AttachmentKindOpaque
	}
}

// IsImage indique que la pièce jointe s'affiche comme une image dans la
// conversation, et se transmet telle quelle au modèle.
func (a MessageAttachment) IsImage() bool {
	return a.Kind() == AttachmentKindImage
}

// HumanSize rend la taille d'un fichier de façon lisible. Le domaine porte
// cette mise en forme parce qu'elle apparaît aussi bien dans l'interface que
// dans le texte transmis au modèle — deux endroits qui doivent dire la même
// chose, et qui ne peuvent pas partager un utilitaire de la couche HTTP.
func HumanSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d o", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %co", float64(size)/float64(div), "kMGT"[exp])
}
