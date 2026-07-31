package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

// ChatMediaService porte les cas d'usage des médias produits par les outils
// MCP au cours d'une conversation : leur conservation pendant la génération,
// et leur consultation ensuite.
//
// Le contenu binaire va dans un port.AttachmentStore, dont la référence opaque
// devient l'adresse publique du média ; la base ne garde que le lien
// référence ↔ session, qui est ce sur quoi porte l'autorisation.
type ChatMediaService struct {
	media    port.ChatMediaRepository
	store    port.AttachmentStore
	sessions port.SessionRepository
	shares   port.ShareRepository
}

func NewChatMediaService(
	media port.ChatMediaRepository,
	store port.AttachmentStore,
	sessions port.SessionRepository,
	shares port.ShareRepository,
) *ChatMediaService {
	return &ChatMediaService{media: media, store: store, sessions: sessions, shares: shares}
}

var _ port.ToolMediaStore = (*ChatMediaService)(nil)

// StoreToolMedia implémente port.ToolMediaStore.
func (s *ChatMediaService) StoreToolMedia(ctx context.Context, sessionID model.SessionID, toolName string, mimeType string, alt string, data []byte) (string, error) {
	ref, _, _, err := s.store.Save(ctx, mediaFilename(toolName, mimeType), bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("stockage du média de l'outil %q: %w", toolName, err)
	}

	m := &model.ChatMedia{
		SessionID: sessionID,
		Ref:       model.MediaRef(ref),
		MimeType:  mimeType,
		Alt:       alt,
		ToolName:  toolName,
		CreatedAt: time.Now(),
	}
	if err := s.media.Save(ctx, m); err != nil {
		return "", err
	}

	return m.URL(), nil
}

// Open résout un média pour viewer et retourne son contenu et son type MIME.
//
// L'accès est ouvert au propriétaire de la session, et à quiconque dispose du
// lien lorsque la conversation est partagée publiquement — sans quoi les
// images d'une conversation partagée apparaîtraient cassées, alors même que le
// texte qui les entoure est, lui, public. Tout autre cas renvoie ErrNotFound :
// distinguer l'interdit de l'inexistant révélerait l'existence de médias
// appartenant à d'autres utilisateurs.
//
// viewer nil correspond à une consultation non authentifiée (vue publique).
func (s *ChatMediaService) Open(ctx context.Context, ref model.MediaRef, viewer *model.User) (io.ReadCloser, string, error) {
	m, err := s.media.FindByRef(ctx, ref)
	if err != nil {
		return nil, "", err
	}
	if m == nil {
		return nil, "", ErrNotFound
	}

	allowed, err := s.isVisible(ctx, m, viewer)
	if err != nil {
		return nil, "", err
	}
	if !allowed {
		return nil, "", ErrNotFound
	}

	content, _, err := s.store.Open(ctx, string(m.Ref))
	if err != nil {
		return nil, "", fmt.Errorf("lecture du média %q: %w", ref, err)
	}

	return content, m.MimeType, nil
}

// isVisible applique la règle d'accès de Open.
func (s *ChatMediaService) isVisible(ctx context.Context, m *model.ChatMedia, viewer *model.User) (bool, error) {
	if viewer != nil {
		sess, err := s.sessions.FindByID(ctx, m.SessionID)
		if err != nil {
			return false, err
		}
		if sess != nil && sess.UserID == viewer.ID {
			return true, nil
		}
	}

	share, err := s.shares.FindActiveBySession(ctx, m.SessionID)
	if err != nil {
		return false, err
	}

	return share != nil && share.IsActive(), nil
}

// DeleteBySession purge les médias d'une session supprimée.
func (s *ChatMediaService) DeleteBySession(ctx context.Context, sessionID model.SessionID) error {
	return s.media.DeleteBySession(ctx, sessionID)
}

// mediaFilename compose un nom de fichier lisible pour le média, à partir de
// l'outil qui l'a produit et de son type MIME. Le store assainit ce nom et ne
// s'en sert jamais comme chemin de confiance (cf. port.AttachmentStore.Save) ;
// il n'a donc qu'une valeur descriptive.
func mediaFilename(toolName string, mimeType string) string {
	name := toolName
	if name == "" {
		name = "media"
	}

	// Le premier suffixe connu suffit : il ne sert qu'à ce qu'un fichier
	// extrait du store porte une extension plausible.
	if exts, err := mime.ExtensionsByType(mimeType); err == nil && len(exts) > 0 {
		return name + exts[0]
	}

	if _, subtype, found := strings.Cut(mimeType, "/"); found && subtype != "" {
		return name + "." + subtype
	}

	return name
}
