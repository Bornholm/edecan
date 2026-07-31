package model

import "time"

// MediaRef est la référence publique d'un média de chat : opaque, non
// devinable, et utilisable telle quelle comme segment d'URL (cf. route
// /chat/media/{ref}). Elle est produite par le port.AttachmentStore qui
// détient le contenu — edecán ne stocke jamais les octets en base.
type MediaRef string

// ChatMedia est un média produit par un outil MCP au cours d'une session de
// chat (typiquement la capture d'écran qu'un serveur documentaire renvoie à
// l'agent), conservé pour pouvoir être affiché dans la conversation.
//
// L'entité ne porte que le lien référence ↔ session : c'est lui qui autorise
// l'accès (le propriétaire de la session, ou quiconque dispose du lien de
// partage public lorsque la conversation est partagée).
type ChatMedia struct {
	ID        MediaID
	SessionID SessionID
	Ref       MediaRef
	MimeType  string
	// Alt est le texte alternatif proposé à l'agent lorsqu'il insère le média
	// dans sa réponse. Il n'est pas contraignant : le modèle reste libre de le
	// reformuler dans son propre Markdown.
	Alt string
	// ToolName nomme l'outil qui a produit le média — utile pour comprendre
	// l'origine d'une image en journalisation comme en débogage.
	ToolName  string
	CreatedAt time.Time
}

// URL est l'adresse à laquelle le média est servi. Elle est stable et
// absolue-relative (elle ne dépend ni du projet ni de la session), ce qui la
// rend valable aussi bien dans la conversation authentifiée que dans sa vue
// publique partagée.
func (m ChatMedia) URL() string {
	return "/chat/media/" + string(m.Ref)
}
