package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
	gormrepo "edecan/internal/infra/persistence/gorm"
)

// forge est un backend de tickets en mémoire.
type forge struct {
	port.TicketBackend
	tickets map[model.TicketRef]*model.Ticket
	gets    int
	since   time.Time
	// setErr fait échouer SetStatus ; onList et onGet s'exécutent pendant un
	// relevé, juste après la lecture correspondante.
	setErr        error
	onList, onGet func()
	// onSet s'exécute avant que le changement d'état ne prenne effet.
	onSet func()
	// lostReply fait échouer SetStatus alors que le changement a eu lieu.
	lostReply bool
}

func (f *forge) Create(_ context.Context, t model.NewTicket) (*model.Ticket, error) {
	ticket := &model.Ticket{Ref: "7", Title: t.Title, Body: t.Body, Status: model.TicketStatusOpen, UpdatedAt: time.Now()}
	f.tickets[ticket.Ref] = ticket
	return ticket, nil
}

func (f *forge) Get(_ context.Context, ref model.TicketRef) (*model.Ticket, error) {
	f.gets++
	t, ok := f.tickets[ref]
	if !ok {
		return nil, port.ErrTicketNotFound
	}
	copied := *t
	if hook := f.onGet; hook != nil {
		f.onGet = nil
		hook()
	}
	return &copied, nil
}

func (f *forge) ListUpdatedSince(_ context.Context, since time.Time) ([]model.TicketRef, error) {
	f.since = since
	refs := []model.TicketRef{"999"}
	for ref, t := range f.tickets {
		if !t.UpdatedAt.Before(since) {
			refs = append(refs, ref)
		}
	}
	if hook := f.onList; hook != nil {
		f.onList = nil
		hook()
	}
	return refs, nil
}

func (f *forge) SetStatus(ctx context.Context, ref model.TicketRef, status model.TicketStatus) error {
	if f.setErr != nil {
		return f.setErr
	}
	if hook := f.onSet; hook != nil {
		f.onSet = nil
		hook()
	}
	f.tickets[ref].Status, f.tickets[ref].UpdatedAt = status, time.Now()
	if f.lostReply {
		return context.DeadlineExceeded
	}
	return ctx.Err()
}

func (f *forge) comment(id, author, body string) {
	t := f.tickets["7"]
	t.Comments = append(t.Comments, model.Comment{ID: id, AuthorDisplayName: author, Body: body, CreatedAt: time.Now()})
	t.UpdatedAt = time.Now()
}

type mailbox struct {
	sent []port.TicketUpdateMail
	err  error
}

func (m *mailbox) SendTicketUpdate(_ context.Context, mail port.TicketUpdateMail) error {
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, mail)
	return nil
}

type notifierBench struct {
	*testing.T
	forge     *forge
	mail      *mailbox
	tickets   *TicketService
	notifier  *TicketNotifier
	mappings  port.TicketMappingRepository
	requester *model.User
	member    bool
}

func newNotifierBench(t *testing.T) *notifierBench {
	t.Helper()
	db, err := gormrepo.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	b := &notifierBench{T: t, forge: &forge{tickets: map[model.TicketRef]*model.Ticket{}}, mail: &mailbox{}, member: true}
	users := gormrepo.NewUserRepository(db)
	b.requester = &model.User{Email: "camille@example.test", DisplayName: "Camille", IdPName: "x", OIDCSubject: "1"}
	if err := users.Save(context.Background(), b.requester); err != nil {
		t.Fatal(err)
	}
	b.mappings = gormrepo.NewTicketMappingRepository(db)
	backends := map[model.TicketBackendID]port.TicketBackend{"f": b.forge}
	b.tickets = NewTicketService(backends, nil, b.mappings, gormrepo.NewSessionRepository(db),
		map[model.ProjectID]model.Project{"p": {ID: "p", TicketBackend: "f"}}, nil, nil)
	b.notifier = NewTicketNotifier(backends, b.mappings, users, b.mail,
		func(string, model.ProjectID) bool { return b.member }, "https://edecan.test/", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, _, err := b.tickets.CreateDirect(context.Background(), "p", b.requester, "Export illisible", "Corps", nil, ""); err != nil {
		t.Fatal(err)
	}
	return b
}

// check effectue un relevé et retourne les courriels qu'il a produits.
func (b *notifierBench) check() []port.TicketUpdateMail {
	b.Helper()
	b.mail.sent = nil
	b.notifier.Check(context.Background())
	return b.mail.sent
}

func TestNotifierReplyAndClosure(t *testing.T) {
	b := newNotifierBench(t)
	if got := b.check(); len(got) != 0 {
		t.Fatalf("ticket tout juste créé : %+v", got)
	}

	b.forge.comment("1", "camille-forge", appendRequesterMetadata("Une précision", b.requester))
	if got := b.check(); len(got) != 0 {
		t.Fatalf("le demandeur est prévenu de son propre message : %+v", got)
	}

	agent := &model.User{Email: "support@example.test", DisplayName: "Dominique"}
	b.forge.comment("2", "compte-technique", appendRequesterMetadata("Depuis edecán", agent))
	b.forge.comment("3", "Sacha", "Depuis la forge")
	got := b.check()
	if len(got) != 1 || len(got[0].Replies) != 2 || got[0].Closed {
		t.Fatalf("courriels = %+v", got)
	}
	m := got[0]
	if m.To != b.requester.Email || m.Lang != "fr" || m.URL != "https://edecan.test/projects/p/tickets/7" || m.Title != "Export illisible" {
		t.Errorf("courriel = %+v", m)
	}
	if m.Replies[0] != (port.TicketReply{Author: "Dominique", Body: "Depuis edecán"}) || m.Replies[1].Author != "Sacha" {
		t.Errorf("réponses = %+v", m.Replies)
	}
	if got := b.check(); len(got) != 0 {
		t.Fatalf("courriel répété : %+v", got)
	}

	// Réponse et clôture relevées ensemble : un seul courriel. La réponse déjà
	// annoncée a entre-temps été supprimée.
	b.forge.tickets["7"].Comments = b.forge.tickets["7"].Comments[:2]
	b.forge.comment("4", "Sacha", "C'est corrigé")
	if err := b.forge.SetStatus(context.Background(), "7", model.TicketStatusClosed); err != nil {
		t.Fatal(err)
	}
	got = b.check()
	if len(got) != 1 || !got[0].Closed || len(got[0].Replies) != 1 || got[0].Replies[0].Body != "C'est corrigé" {
		t.Fatalf("courriels = %+v", got)
	}
}

func TestNotifierOwnClosure(t *testing.T) {
	b := newNotifierBench(t)
	ctx := context.Background()
	if err := b.tickets.SetStatus(ctx, "p", b.requester, model.RoleUser, "7", model.TicketStatusClosed); err != nil {
		t.Fatal(err)
	}
	if got := b.check(); len(got) != 0 {
		t.Fatalf("le demandeur est prévenu de sa propre clôture : %+v", got)
	}

	support := &model.User{ID: 99, Email: "support@example.test"}
	for _, status := range []model.TicketStatus{model.TicketStatusOpen, model.TicketStatusClosed} {
		if err := b.tickets.SetStatus(ctx, "p", support, model.RoleSupport, "7", status); err != nil {
			t.Fatal(err)
		}
		if got := b.check(); len(got) != map[model.TicketStatus]int{model.TicketStatusClosed: 1}[status] {
			t.Errorf("%s par le support : %+v", status, got)
		}
	}
}

// Une clôture refusée par le backend ne doit pas faire taire la vraie, plus tard.
func TestNotifierFailedOwnClosure(t *testing.T) {
	b := newNotifierBench(t)
	ctx := context.Background()
	b.forge.setErr = errors.New("indisponible")
	if err := b.tickets.SetStatus(ctx, "p", b.requester, model.RoleUser, "7", model.TicketStatusClosed); err == nil {
		t.Fatal("erreur attendue")
	}
	b.forge.setErr = nil
	if err := b.forge.SetStatus(ctx, "7", model.TicketStatusClosed); err != nil {
		t.Fatal(err)
	}
	if got := b.check(); len(got) != 1 || !got[0].Closed {
		t.Fatalf("courriels = %+v", got)
	}
}

// La page quittée ou la réponse de la forge perdue pendant l'appel n'empêchent
// pas la clôture : le demandeur n'a toujours pas à en être prévenu.
func TestNotifierInterruptedOwnClosure(t *testing.T) {
	for _, lostReply := range []bool{false, true} {
		b := newNotifierBench(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		b.forge.onSet, b.forge.lostReply = cancel, lostReply
		if err := b.tickets.SetStatus(ctx, "p", b.requester, model.RoleUser, "7", model.TicketStatusClosed); (err != nil) != lostReply {
			t.Errorf("réponse perdue %t : erreur = %v", lostReply, err)
		}
		if got := b.check(); len(got) != 0 {
			t.Errorf("réponse perdue %t : courriels inattendus : %+v", lostReply, got)
		}
	}
}

// Le demandeur peut clore son ticket pendant un relevé, qui écrit ensuite un
// suivi fondé sur ce qu'il a lu avant.
func TestNotifierOwnClosureDuringCheck(t *testing.T) {
	for _, moment := range []string{"liste", "ticket"} {
		b := newNotifierBench(t)
		closeTicket := func() {
			if err := b.tickets.SetStatus(context.Background(), "p", b.requester, model.RoleUser, "7", model.TicketStatusClosed); err != nil {
				t.Fatal(err)
			}
		}
		if moment == "liste" {
			// Ticket inchangé depuis longtemps : le relevé ne le relit pas.
			b.forge.tickets["7"].UpdatedAt = time.Now().Add(-time.Hour)
			b.forge.onList = closeTicket
		} else {
			b.forge.onGet = closeTicket
		}
		for i := range 2 {
			if got := b.check(); len(got) != 0 {
				t.Errorf("%s, relevé %d : le demandeur est prévenu de sa propre clôture : %+v", moment, i+1, got)
			}
		}
	}
}

// Un relevé commencé pendant l'appel à la forge lit le ticket encore ouvert : il
// peut n'enregistrer ce qu'il a lu qu'une fois la clôture terminée, ou avant.
func TestNotifierCheckDuringOwnClosure(t *testing.T) {
	for _, tc := range []struct{ late, untracked bool }{{true, false}, {false, false}, {true, true}, {false, true}} {
		late := tc.late
		b := newNotifierBench(t)
		if tc.untracked {
			m, err := b.mappings.FindByRef(context.Background(), "f", "7")
			if err != nil {
				t.Fatal(err)
			}
			if err := b.mappings.SaveFollowUp(context.Background(), m.ID, 0, model.TicketFollowUp{}); err != nil {
				t.Fatal(err)
			}
			b.forge.comment("1", "Sacha", "Ancienne réponse")
		}
		b.mail.sent = nil
		read, saved, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
		b.forge.onGet = func() {
			close(read)
			if late {
				<-closed
			}
		}
		b.forge.onSet = func() {
			go func() {
				b.notifier.Check(context.Background())
				close(saved)
			}()
			<-read
			if !late {
				<-saved
			}
		}
		if err := b.tickets.SetStatus(context.Background(), "p", b.requester, model.RoleUser, "7", model.TicketStatusClosed); err != nil {
			t.Fatal(err)
		}
		close(closed)
		<-saved
		if got := append(b.mail.sent, b.check()...); len(got) != 0 {
			t.Errorf("%+v : courriels inattendus : %+v", tc, got)
		}
	}
}

// Un ticket clos par son demandeur avant tout relevé reste muet, et le suivi
// reprend ensuite normalement.
func TestNotifierOwnClosureUntracked(t *testing.T) {
	b := newNotifierBench(t)
	ctx := context.Background()
	m, err := b.mappings.FindByRef(ctx, "f", "7")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.mappings.SaveFollowUp(ctx, m.ID, 0, model.TicketFollowUp{}); err != nil {
		t.Fatal(err)
	}
	b.forge.comment("1", "Sacha", "Ancienne réponse")
	if err := b.tickets.SetStatus(ctx, "p", b.requester, model.RoleUser, "7", model.TicketStatusClosed); err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	b.notifier.logger = slog.New(slog.NewTextHandler(&logs, nil))
	if got := b.check(); len(got) != 0 || logs.Len() != 0 {
		t.Fatalf("courriels = %+v, journal = %s", got, logs.String())
	}
	b.forge.comment("2", "Sacha", "Nouvelle réponse")
	if got := b.check(); len(got) != 1 || len(got[0].Replies) != 1 || got[0].Closed {
		t.Fatalf("courriels = %+v", got)
	}
}

func TestNotifierRetriesThenForgets(t *testing.T) {
	b := newNotifierBench(t)
	b.forge.comment("1", "Sacha", "Réponse")
	b.mail.err = errors.New("serveur injoignable")
	b.check()
	b.mail.err = nil
	if got := b.check(); len(got) != 1 {
		t.Fatalf("après un échec, courriels = %+v", got)
	}

	b.forge.comment("2", "Sacha", "Autre réponse")
	b.notifier.now = func() time.Time { return time.Now().Add(followUpMaxAge + time.Hour) }
	if got := b.check(); len(got) != 0 {
		t.Fatalf("suivi périmé, courriels = %+v", got)
	}
}

func TestNotifierWithoutAccess(t *testing.T) {
	b := newNotifierBench(t)
	b.member = false
	b.forge.comment("1", "Sacha", "Réponse")
	if got := b.check(); len(got) != 0 {
		t.Fatalf("ancien membre prévenu : %+v", got)
	}
}

// Un ticket antérieur à la fonctionnalité est suivi à partir de son état actuel,
// et un ticket disparu n'est pas rechargé à chaque relevé.
func TestNotifierUntrackedAndDeleted(t *testing.T) {
	b := newNotifierBench(t)
	ctx := context.Background()
	m, err := b.mappings.FindByRef(ctx, "f", "7")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.mappings.SaveFollowUp(ctx, m.ID, 0, model.TicketFollowUp{}); err != nil {
		t.Fatal(err)
	}
	b.forge.comment("1", "Sacha", "Ancienne réponse")
	if got := b.check(); len(got) != 0 {
		t.Fatalf("courriel rétroactif : %+v", got)
	}
	b.forge.comment("2", "Sacha", "Nouvelle réponse")
	if got := b.check(); len(got) != 1 || len(got[0].Replies) != 1 {
		t.Fatalf("courriels = %+v", got)
	}

	delete(b.forge.tickets, "7")
	if err := b.mappings.SaveFollowUp(ctx, m.ID, 0, model.TicketFollowUp{}); err != nil {
		t.Fatal(err)
	}
	b.check()
	b.forge.gets = 0
	b.check()
	if b.forge.gets != 0 {
		t.Errorf("ticket supprimé rechargé %d fois", b.forge.gets)
	}
	if age := time.Since(b.forge.since); age > followUpOverlap+time.Minute {
		t.Errorf("le relevé repart de trop loin : %v", age)
	}
}
