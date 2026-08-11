package gorm

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

type messageAttachmentRepository struct{ db *gorm.DB }

// NewMessageAttachmentRepository construit un port.MessageAttachmentRepository
// basé sur GORM/SQLite.
func NewMessageAttachmentRepository(db *gorm.DB) port.MessageAttachmentRepository {
	return &messageAttachmentRepository{db: db}
}

func (r *messageAttachmentRepository) Save(ctx context.Context, a *model.MessageAttachment) error {
	row := MessageAttachmentRow{
		ID:        uint(a.ID),
		MessageID: uint(a.MessageID),
		SessionID: uint(a.SessionID),
		Ref:       string(a.Ref),
		Filename:  a.Filename,
		MimeType:  a.MimeType,
		Size:      a.Size,
		CreatedAt: a.CreatedAt,
	}
	if err := r.db.WithContext(ctx).Save(&row).Error; err != nil {
		return fmt.Errorf("sauvegarde pièce jointe: %w", err)
	}
	a.ID = model.MessageAttachmentID(row.ID)
	return nil
}

// ListByMessages retourne les pièces jointes des messages désignés. Une liste
// d'identifiants vide ne déclenche aucune requête : GORM traduirait un IN vide
// en condition toujours fausse, mais l'aller-retour serait gratuit.
func (r *messageAttachmentRepository) ListByMessages(ctx context.Context, ids []model.MessageID) ([]*model.MessageAttachment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw := make([]uint, 0, len(ids))
	for _, id := range ids {
		raw = append(raw, uint(id))
	}

	var rows []MessageAttachmentRow
	err := r.db.WithContext(ctx).
		Where("message_id IN ?", raw).
		Order("created_at ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("listing des pièces jointes: %w", err)
	}
	return toAttachments(rows), nil
}

func (r *messageAttachmentRepository) ListBySession(ctx context.Context, sessionID model.SessionID) ([]*model.MessageAttachment, error) {
	var rows []MessageAttachmentRow
	err := r.db.WithContext(ctx).
		Where("session_id = ?", uint(sessionID)).
		Order("created_at ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("listing des pièces jointes de la session %d: %w", sessionID, err)
	}
	return toAttachments(rows), nil
}

func (r *messageAttachmentRepository) FindByRef(ctx context.Context, ref model.AttachmentRef) (*model.MessageAttachment, error) {
	var row MessageAttachmentRow
	err := r.db.WithContext(ctx).Where("ref = ?", string(ref)).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lecture de la pièce jointe %q: %w", ref, err)
	}
	a := toAttachment(row)
	return &a, nil
}

func (r *messageAttachmentRepository) DeleteByMessages(ctx context.Context, ids []model.MessageID) error {
	if len(ids) == 0 {
		return nil
	}
	raw := make([]uint, 0, len(ids))
	for _, id := range ids {
		raw = append(raw, uint(id))
	}
	if err := r.db.WithContext(ctx).Where("message_id IN ?", raw).Delete(&MessageAttachmentRow{}).Error; err != nil {
		return fmt.Errorf("suppression des pièces jointes de %d messages: %w", len(ids), err)
	}
	return nil
}

func (r *messageAttachmentRepository) DeleteBySession(ctx context.Context, sessionID model.SessionID) error {
	if err := r.db.WithContext(ctx).Where("session_id = ?", uint(sessionID)).Delete(&MessageAttachmentRow{}).Error; err != nil {
		return fmt.Errorf("suppression des pièces jointes de la session %d: %w", sessionID, err)
	}
	return nil
}

func toAttachment(row MessageAttachmentRow) model.MessageAttachment {
	return model.MessageAttachment{
		ID:        model.MessageAttachmentID(row.ID),
		MessageID: model.MessageID(row.MessageID),
		SessionID: model.SessionID(row.SessionID),
		Ref:       model.AttachmentRef(row.Ref),
		Filename:  row.Filename,
		MimeType:  row.MimeType,
		Size:      row.Size,
		CreatedAt: row.CreatedAt,
	}
}

func toAttachments(rows []MessageAttachmentRow) []*model.MessageAttachment {
	out := make([]*model.MessageAttachment, 0, len(rows))
	for _, row := range rows {
		a := toAttachment(row)
		out = append(out, &a)
	}
	return out
}
