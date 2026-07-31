package gorm

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

type chatMediaRepository struct{ db *gorm.DB }

// NewChatMediaRepository construit un port.ChatMediaRepository basé sur
// GORM/SQLite.
func NewChatMediaRepository(db *gorm.DB) port.ChatMediaRepository {
	return &chatMediaRepository{db: db}
}

func (r *chatMediaRepository) Save(ctx context.Context, m *model.ChatMedia) error {
	row := ChatMediaRow{
		ID:        uint(m.ID),
		SessionID: uint(m.SessionID),
		Ref:       string(m.Ref),
		MimeType:  m.MimeType,
		Alt:       m.Alt,
		ToolName:  m.ToolName,
		CreatedAt: m.CreatedAt,
	}
	if err := r.db.WithContext(ctx).Save(&row).Error; err != nil {
		return fmt.Errorf("sauvegarde média de chat: %w", err)
	}
	m.ID = model.MediaID(row.ID)
	return nil
}

func (r *chatMediaRepository) FindByRef(ctx context.Context, ref model.MediaRef) (*model.ChatMedia, error) {
	var row ChatMediaRow
	err := r.db.WithContext(ctx).Where("ref = ?", string(ref)).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("recherche du média de chat: %w", err)
	}

	return &model.ChatMedia{
		ID:        model.MediaID(row.ID),
		SessionID: model.SessionID(row.SessionID),
		Ref:       model.MediaRef(row.Ref),
		MimeType:  row.MimeType,
		Alt:       row.Alt,
		ToolName:  row.ToolName,
		CreatedAt: row.CreatedAt,
	}, nil
}

func (r *chatMediaRepository) DeleteBySession(ctx context.Context, sessionID model.SessionID) error {
	if err := r.db.WithContext(ctx).Where("session_id = ?", uint(sessionID)).Delete(&ChatMediaRow{}).Error; err != nil {
		return fmt.Errorf("suppression des médias de la session %d: %w", sessionID, err)
	}
	return nil
}
