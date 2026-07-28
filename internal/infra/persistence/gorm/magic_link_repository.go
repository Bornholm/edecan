package gorm

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

type magicLinkRepository struct{ db *gorm.DB }

// NewMagicLinkRepository construit un port.MagicLinkRepository basé sur
// GORM/SQLite.
func NewMagicLinkRepository(db *gorm.DB) port.MagicLinkRepository {
	return &magicLinkRepository{db: db}
}

func (r *magicLinkRepository) Save(ctx context.Context, l *model.MagicLink) error {
	row := magicLinkToRow(*l)
	if err := r.db.WithContext(ctx).Save(&row).Error; err != nil {
		return fmt.Errorf("sauvegarde lien de connexion: %w", err)
	}
	l.ID = model.MagicLinkID(row.ID)
	return nil
}

func (r *magicLinkRepository) FindByTokenHash(ctx context.Context, tokenHash string) (*model.MagicLink, error) {
	var row MagicLinkRow
	err := r.db.WithContext(ctx).
		Where("token_hash = ?", tokenHash).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("lecture lien de connexion: %w", err)
	}
	l := magicLinkFromRow(row)
	return &l, nil
}

func (r *magicLinkRepository) DeleteExpired(ctx context.Context, before time.Time) error {
	err := r.db.WithContext(ctx).
		Where("expires_at < ?", before).
		Delete(&MagicLinkRow{}).Error
	if err != nil {
		return fmt.Errorf("purge des liens de connexion expirés: %w", err)
	}
	return nil
}

func magicLinkFromRow(row MagicLinkRow) model.MagicLink {
	return model.MagicLink{
		ID:         model.MagicLinkID(row.ID),
		TokenHash:  row.TokenHash,
		Email:      row.Email,
		ExpiresAt:  row.ExpiresAt,
		ConsumedAt: row.ConsumedAt,
		CreatedAt:  row.CreatedAt,
	}
}

func magicLinkToRow(l model.MagicLink) MagicLinkRow {
	return MagicLinkRow{
		ID:         uint(l.ID),
		TokenHash:  l.TokenHash,
		Email:      l.Email,
		ExpiresAt:  l.ExpiresAt,
		ConsumedAt: l.ConsumedAt,
		CreatedAt:  l.CreatedAt,
	}
}
