package gorm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

type ticketMappingRepository struct{ db *gorm.DB }

// NewTicketMappingRepository construit un port.TicketMappingRepository basé
// sur GORM/SQLite.
func NewTicketMappingRepository(db *gorm.DB) port.TicketMappingRepository {
	return &ticketMappingRepository{db: db}
}

func (r *ticketMappingRepository) Save(ctx context.Context, m *model.TicketMapping) error {
	row := ticketMappingToRow(*m)
	if err := r.db.WithContext(ctx).Save(&row).Error; err != nil {
		return fmt.Errorf("sauvegarde ticket mapping: %w", err)
	}
	m.ID = model.TicketMappingID(row.ID)
	return nil
}

func (r *ticketMappingRepository) FindByRef(ctx context.Context, backendID model.TicketBackendID, ref model.TicketRef) (*model.TicketMapping, error) {
	var row TicketMappingRow
	err := r.db.WithContext(ctx).
		Where("ticket_backend_id = ? AND ref = ?", string(backendID), string(ref)).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("lecture ticket mapping: %w", err)
	}
	m := ticketMappingFromRow(row)
	return &m, nil
}

func (r *ticketMappingRepository) ListByProjectAndUser(ctx context.Context, p model.ProjectID, u model.UserID) ([]*model.TicketMapping, error) {
	var rows []TicketMappingRow
	err := r.db.WithContext(ctx).
		Where("project_id = ? AND requester_id = ?", string(p), uint(u)).
		Order("created_at DESC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("listing ticket mappings par user: %w", err)
	}
	return ticketMappingsFromRows(rows), nil
}

func (r *ticketMappingRepository) ListByProject(ctx context.Context, p model.ProjectID) ([]*model.TicketMapping, error) {
	var rows []TicketMappingRow
	err := r.db.WithContext(ctx).
		Where("project_id = ?", string(p)).
		Order("created_at DESC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("listing ticket mappings par projet: %w", err)
	}
	return ticketMappingsFromRows(rows), nil
}

func (r *ticketMappingRepository) ListByBackend(ctx context.Context, backendID model.TicketBackendID) ([]*model.TicketMapping, error) {
	var rows []TicketMappingRow
	err := r.db.WithContext(ctx).
		Where("ticket_backend_id = ?", string(backendID)).
		Order("id").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("listing ticket mappings par backend: %w", err)
	}
	return ticketMappingsFromRows(rows), nil
}

func (r *ticketMappingRepository) SaveFollowUp(ctx context.Context, id model.TicketMappingID, revision int, f model.TicketFollowUp) error {
	err := r.db.WithContext(ctx).Model(&TicketMappingRow{}).Where("id = ?", uint(id)).
		Updates(map[string]any{
			"known_status":    gorm.Expr("CASE WHEN COALESCE(status_revision, 0) = ? THEN ? ELSE known_status END", revision, string(f.Status)),
			"last_comment_id": f.LastCommentID,
			"last_comment_at": f.LastCommentAt,
			"checked_at":      f.CheckedAt,
		}).Error
	if err != nil {
		return fmt.Errorf("suivi du ticket mapping %d: %w", id, err)
	}
	return nil
}

func (r *ticketMappingRepository) SetKnownStatus(ctx context.Context, id model.TicketMappingID, status model.TicketStatus) error {
	err := r.db.WithContext(ctx).Model(&TicketMappingRow{}).Where("id = ?", uint(id)).
		Updates(map[string]any{
			"known_status":    string(status),
			"status_revision": gorm.Expr("COALESCE(status_revision, 0) + 1"),
		}).Error
	if err != nil {
		return fmt.Errorf("état suivi du ticket mapping %d: %w", id, err)
	}
	return nil
}

func (r *ticketMappingRepository) MarkChecked(ctx context.Context, ids []model.TicketMappingID, at time.Time) error {
	// Par lots : SQLite borne le nombre de paramètres d'une requête.
	for batch := range slices.Chunk(ids, 1000) {
		err := r.db.WithContext(ctx).Model(&TicketMappingRow{}).Where("id IN ?", batch).
			Update("checked_at", at).Error
		if err != nil {
			return fmt.Errorf("date de relevé des ticket mappings: %w", err)
		}
	}
	return nil
}

func (r *ticketMappingRepository) Delete(ctx context.Context, id model.TicketMappingID) error {
	if err := r.db.WithContext(ctx).Delete(&TicketMappingRow{}, uint(id)).Error; err != nil {
		return fmt.Errorf("suppression ticket mapping: %w", err)
	}
	return nil
}

func ticketMappingsFromRows(rows []TicketMappingRow) []*model.TicketMapping {
	mappings := make([]*model.TicketMapping, 0, len(rows))
	for _, row := range rows {
		m := ticketMappingFromRow(row)
		mappings = append(mappings, &m)
	}
	return mappings
}

func ticketMappingFromRow(row TicketMappingRow) model.TicketMapping {
	var sessionID *model.SessionID
	if row.SessionID != nil {
		v := model.SessionID(*row.SessionID)
		sessionID = &v
	}
	return model.TicketMapping{
		ID:              model.TicketMappingID(row.ID),
		ProjectID:       model.ProjectID(row.ProjectID),
		TicketBackendID: model.TicketBackendID(row.TicketBackendID),
		Ref:             model.TicketRef(row.Ref),
		RequesterID:     model.UserID(row.RequesterID),
		SessionID:       sessionID,
		CreatedAt:       row.CreatedAt,
		Lang:            row.Lang,
		FollowUp: model.TicketFollowUp{
			Status:         model.TicketStatus(row.KnownStatus),
			StatusRevision: row.StatusRevision,
			LastCommentID:  row.LastCommentID,
			LastCommentAt:  row.LastCommentAt,
			CheckedAt:      row.CheckedAt,
		},
	}
}

func ticketMappingToRow(m model.TicketMapping) TicketMappingRow {
	var sessionID *uint
	if m.SessionID != nil {
		v := uint(*m.SessionID)
		sessionID = &v
	}
	return TicketMappingRow{
		ID:              uint(m.ID),
		ProjectID:       string(m.ProjectID),
		TicketBackendID: string(m.TicketBackendID),
		Ref:             string(m.Ref),
		RequesterID:     uint(m.RequesterID),
		SessionID:       sessionID,
		CreatedAt:       m.CreatedAt,
		Lang:            m.Lang,
		KnownStatus:     string(m.FollowUp.Status),
		StatusRevision:  m.FollowUp.StatusRevision,
		LastCommentID:   m.FollowUp.LastCommentID,
		LastCommentAt:   m.FollowUp.LastCommentAt,
		CheckedAt:       m.FollowUp.CheckedAt,
	}
}
