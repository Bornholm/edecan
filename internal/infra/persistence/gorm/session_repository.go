package gorm

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

type sessionRepository struct{ db *gorm.DB }

// NewSessionRepository construit un port.SessionRepository basé sur GORM/SQLite.
func NewSessionRepository(db *gorm.DB) port.SessionRepository {
	return &sessionRepository{db: db}
}

func (r *sessionRepository) Save(ctx context.Context, s *model.Session) error {
	row := sessionToRow(*s)
	query := r.db.WithContext(ctx)
	if row.ID != 0 {
		query = query.Omit("Title")
	}
	if err := query.Save(&row).Error; err != nil {
		return fmt.Errorf("sauvegarde session: %w", err)
	}
	s.ID = model.SessionID(row.ID)
	return nil
}

func (r *sessionRepository) FindByID(ctx context.Context, id model.SessionID) (*model.Session, error) {
	var row SessionRow
	if err := r.db.WithContext(ctx).First(&row, uint(id)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("lecture session %d: %w", id, err)
	}
	s := sessionFromRow(row)
	return &s, nil
}

// ListByUserAndProject filtre en SQL — le cloisonnement par utilisateur ne
// doit jamais reposer sur un filtrage applicatif a posteriori
// (cf. PLAN.md §Phase 1).
func (r *sessionRepository) ListByUserAndProject(ctx context.Context, u model.UserID, p model.ProjectID) ([]*model.Session, error) {
	var rows []SessionRow
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND project_id = ?", uint(u), string(p)).
		Order("updated_at DESC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("listing sessions: %w", err)
	}

	sessions := make([]*model.Session, 0, len(rows))
	for _, row := range rows {
		s := sessionFromRow(row)
		sessions = append(sessions, &s)
	}
	if err := r.fillExcerpts(ctx, u, p, sessions); err != nil {
		return nil, err
	}
	return sessions, nil
}

// excerptLength évite de rapatrier des messages entiers. L'extrait est ensuite
// raccourci par model.NormalizeSessionTitle ; la marge couvre les blancs qu'elle
// supprime.
const excerptLength = 200

// fillExcerpts renseigne Excerpt sur les sessions sans titre, en une seule
// requête, filtrée elle aussi par utilisateur.
func (r *sessionRepository) fillExcerpts(ctx context.Context, u model.UserID, p model.ProjectID, sessions []*model.Session) error {
	untitled := make(map[model.SessionID]*model.Session)
	for _, s := range sessions {
		if s.Title == "" {
			untitled[s.ID] = s
		}
	}
	if len(untitled) == 0 {
		return nil
	}

	var rows []struct {
		SessionID uint
		Excerpt   string
	}
	err := r.db.WithContext(ctx).Raw(`
		SELECT m.session_id, substr(m.content, 1, ?) AS excerpt
		FROM messages m
		WHERE m.id IN (
			SELECT MIN(f.id)
			FROM messages f
			JOIN sessions s ON s.id = f.session_id
			WHERE s.user_id = ? AND s.project_id = ? AND s.title = ''
				AND f.role = ? AND f.content <> ''
			GROUP BY f.session_id
		)`, excerptLength, uint(u), string(p), string(model.MessageRoleUser)).Scan(&rows).Error
	if err != nil {
		return fmt.Errorf("lecture des extraits de sessions: %w", err)
	}
	for _, row := range rows {
		if s, ok := untitled[model.SessionID(row.SessionID)]; ok {
			s.Excerpt = model.NormalizeSessionTitle(row.Excerpt)
		}
	}
	return nil
}

// SetTitle utilise UpdateColumn, qui laisse updated_at inchangé : titrer une
// conversation n'est pas une activité et ne doit pas la remonter dans la liste.
func (r *sessionRepository) SetTitle(ctx context.Context, id model.SessionID, u model.UserID, title string, onlyIfEmpty bool) (bool, error) {
	query := r.db.WithContext(ctx).Model(&SessionRow{}).Where("id = ? AND user_id = ?", uint(id), uint(u))
	if onlyIfEmpty {
		query = query.Where("title = ''")
	}
	result := query.UpdateColumn("title", title)
	if result.Error != nil {
		return false, fmt.Errorf("titre de la session %d: %w", id, result.Error)
	}
	return result.RowsAffected > 0, nil
}

// FindMostRecentByUser filtre en SQL, tous projets confondus — utilisé pour
// reprendre l'utilisateur sur son dernier projet actif à la connexion.
func (r *sessionRepository) FindMostRecentByUser(ctx context.Context, u model.UserID) (*model.Session, error) {
	var row SessionRow
	err := r.db.WithContext(ctx).
		Where("user_id = ?", uint(u)).
		Order("updated_at DESC").
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("recherche de la session la plus récente: %w", err)
	}
	s := sessionFromRow(row)
	return &s, nil
}

// Delete supprime définitivement la session — l'appelant (couche service)
// DOIT avoir vérifié la propriété au préalable.
func (r *sessionRepository) Delete(ctx context.Context, id model.SessionID) error {
	if err := r.db.WithContext(ctx).Delete(&SessionRow{}, uint(id)).Error; err != nil {
		return fmt.Errorf("suppression session %d: %w", id, err)
	}
	return nil
}

func sessionFromRow(row SessionRow) model.Session {
	var ref *model.TicketRef
	if row.ConvertedTicketRef != nil {
		v := model.TicketRef(*row.ConvertedTicketRef)
		ref = &v
	}
	return model.Session{
		ID:                 model.SessionID(row.ID),
		ProjectID:          model.ProjectID(row.ProjectID),
		UserID:             model.UserID(row.UserID),
		Title:              row.Title,
		Status:             model.SessionStatus(row.Status),
		ConvertedTicketRef: ref,
		CreatedAt:          row.CreatedAt,
		UpdatedAt:          row.UpdatedAt,
	}
}

func sessionToRow(s model.Session) SessionRow {
	var ref *string
	if s.ConvertedTicketRef != nil {
		v := string(*s.ConvertedTicketRef)
		ref = &v
	}
	return SessionRow{
		ID:                 uint(s.ID),
		ProjectID:          string(s.ProjectID),
		UserID:             uint(s.UserID),
		Title:              s.Title,
		Status:             string(s.Status),
		ConvertedTicketRef: ref,
		CreatedAt:          s.CreatedAt,
		UpdatedAt:          s.UpdatedAt,
	}
}
