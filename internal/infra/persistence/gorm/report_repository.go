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

type reportRepository struct{ db *gorm.DB }

// NewReportRepository construit un port.ReportRepository basé sur GORM/SQLite.
func NewReportRepository(db *gorm.DB) port.ReportRepository {
	return &reportRepository{db: db}
}

func (r *reportRepository) Save(ctx context.Context, report *model.ConversationReport) error {
	row := ConversationReportRow{
		ID:        uint(report.ID),
		Token:     report.Token,
		SessionID: uint(report.SessionID),
		Content:   report.Content,
		CreatedAt: report.CreatedAt,
	}
	if err := r.db.WithContext(ctx).Save(&row).Error; err != nil {
		return fmt.Errorf("sauvegarde signalement: %w", err)
	}
	report.ID = model.ReportID(row.ID)
	return nil
}

func (r *reportRepository) FindByToken(ctx context.Context, token string) (*model.ConversationReport, error) {
	var row ConversationReportRow
	err := r.db.WithContext(ctx).Where("token = ?", token).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lecture signalement: %w", err)
	}
	return &model.ConversationReport{
		ID:        model.ReportID(row.ID),
		Token:     row.Token,
		SessionID: model.SessionID(row.SessionID),
		Content:   row.Content,
		CreatedAt: row.CreatedAt,
	}, nil
}

func (r *reportRepository) Delete(ctx context.Context, id model.ReportID) error {
	if err := r.db.WithContext(ctx).Delete(&ConversationReportRow{}, uint(id)).Error; err != nil {
		return fmt.Errorf("suppression signalement %d: %w", id, err)
	}
	return nil
}

func (r *reportRepository) DeleteBefore(ctx context.Context, before time.Time) error {
	if err := r.db.WithContext(ctx).Where("created_at < ?", before).Delete(&ConversationReportRow{}).Error; err != nil {
		return fmt.Errorf("purge des signalements: %w", err)
	}
	return nil
}
