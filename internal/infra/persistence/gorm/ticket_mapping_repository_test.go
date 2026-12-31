package gorm

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"edecan/internal/core/model"
)

// Les colonnes de suivi ont été ajoutées à une table existante : elles valent
// NULL sur les lignes antérieures.
func TestTicketMappingWithoutFollowUp(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := NewTicketMappingRepository(db)
	m := &model.TicketMapping{ProjectID: "p", TicketBackendID: "f", Ref: "7", RequesterID: 1}
	if err := repo.Save(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE ticket_mappings SET lang = NULL, known_status = NULL, status_revision = NULL, last_comment_id = NULL, last_comment_at = NULL, checked_at = NULL").Error; err != nil {
		t.Fatal(err)
	}

	read, err := repo.FindByRef(ctx, "f", "7")
	if err != nil || read == nil || read.FollowUp != (model.TicketFollowUp{}) {
		t.Fatalf("mapping = %+v, erreur = %v", read, err)
	}
	next := model.TicketFollowUp{Status: model.TicketStatusOpen, CheckedAt: time.Now()}
	if err := repo.SaveFollowUp(ctx, m.ID, read.FollowUp.StatusRevision, next); err != nil {
		t.Fatal(err)
	}
	if read, err = repo.FindByRef(ctx, "f", "7"); err != nil || read.FollowUp.Status != model.TicketStatusOpen {
		t.Fatalf("mapping = %+v, erreur = %v", read, err)
	}
}
