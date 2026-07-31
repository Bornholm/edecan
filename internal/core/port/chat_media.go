package port

import (
	"context"

	"edecan/internal/core/model"
)

// ChatMediaRepository persiste le lien référence ↔ session des médias produits
// par les outils MCP. Le contenu binaire, lui, vit dans un AttachmentStore.
type ChatMediaRepository interface {
	Save(ctx context.Context, m *model.ChatMedia) error
	// FindByRef résout un média par sa référence publique. Retourne
	// (nil, nil) lorsqu'aucun média ne correspond — c'est l'appelant qui
	// décide du code de réponse, sans distinguer l'inexistant de l'interdit.
	FindByRef(ctx context.Context, ref model.MediaRef) (*model.ChatMedia, error)
	// DeleteBySession supprime les médias d'une session — appelé lors de la
	// suppression de celle-ci (cf. SessionRepository.Delete).
	DeleteBySession(ctx context.Context, sessionID model.SessionID) error
}

// ToolMediaStore recueille les médias qu'un outil MCP renvoie au cours d'une
// génération, et retourne l'URL à laquelle chacun sera servi.
//
// C'est ce qui permet à l'agent de *montrer* une image plutôt que d'en parler :
// le résultat de l'outil porte des octets, inaffichables tels quels dans une
// réponse Markdown ; une fois stockés, ils ont une adresse que le modèle peut
// insérer dans son texte.
type ToolMediaStore interface {
	// StoreToolMedia persiste data pour la session de chat sessionID et
	// retourne l'URL publique du média. alt sert de texte alternatif proposé,
	// toolName nomme l'outil à l'origine du média.
	StoreToolMedia(ctx context.Context, sessionID model.SessionID, toolName string, mimeType string, alt string, data []byte) (string, error)
}
