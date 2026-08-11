package service

import (
	"context"
	"fmt"
	"io"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

// AttachmentService porte les cas d'usage des fichiers joints par l'utilisateur
// à ses messages : leur conservation à l'envoi, leur consultation ensuite, et
// leur transmission au ticket lors d'un handover.
//
// Comme pour les médias d'outils, le contenu binaire va dans un
// port.AttachmentStore dont la référence opaque devient l'adresse publique ; la
// base ne garde que les métadonnées et le lien vers le message, qui est ce sur
// quoi porte l'autorisation.
type AttachmentService struct {
	attachments port.MessageAttachmentRepository
	store       port.AttachmentStore
	sessions    port.SessionRepository
	shares      port.ShareRepository
}

func NewAttachmentService(
	attachments port.MessageAttachmentRepository,
	store port.AttachmentStore,
	sessions port.SessionRepository,
	shares port.ShareRepository,
) *AttachmentService {
	return &AttachmentService{attachments: attachments, store: store, sessions: sessions, shares: shares}
}

// ListBySession retourne les pièces jointes de la session, dans l'ordre où
// elles ont été jointes, après vérification de propriété — c'est ce qui alimente
// le ticket lors d'un handover.
func (s *AttachmentService) ListBySession(ctx context.Context, sessionID model.SessionID, userID model.UserID) ([]*model.MessageAttachment, error) {
	if _, err := getOwnedSession(ctx, s.sessions, sessionID, userID); err != nil {
		return nil, err
	}
	return s.attachments.ListBySession(ctx, sessionID)
}

// Open résout une pièce jointe pour viewer et retourne son contenu et ses
// métadonnées. La règle d'accès est celle des médias d'outils : le propriétaire
// de la session, ou quiconque dispose du lien lorsque la conversation est
// partagée — sans quoi les fichiers d'une conversation partagée seraient
// inaccessibles alors que le texte qui les mentionne est, lui, public. Tout
// autre cas renvoie ErrNotFound, pour ne pas révéler l'existence de fichiers
// appartenant à d'autres utilisateurs.
//
// viewer nil correspond à une consultation non authentifiée (vue publique).
func (s *AttachmentService) Open(ctx context.Context, ref model.AttachmentRef, viewer *model.User) (io.ReadCloser, *model.MessageAttachment, error) {
	a, err := s.attachments.FindByRef(ctx, ref)
	if err != nil {
		return nil, nil, err
	}
	if a == nil {
		return nil, nil, ErrNotFound
	}

	allowed, err := sessionVisibleTo(ctx, s.sessions, s.shares, a.SessionID, viewer)
	if err != nil {
		return nil, nil, err
	}
	if !allowed {
		return nil, nil, ErrNotFound
	}

	content, _, err := s.store.Open(ctx, string(a.Ref))
	if err != nil {
		return nil, nil, fmt.Errorf("lecture de la pièce jointe %q: %w", ref, err)
	}
	return content, a, nil
}
