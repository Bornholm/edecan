package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"edecan/internal/auth"
	"edecan/internal/core/model"
	"edecan/internal/core/port"
	"edecan/internal/core/service"
	gormrepo "edecan/internal/infra/persistence/gorm"
	"edecan/internal/registry"
)

// slowForge répond après un délai et note combien d'appels se chevauchent.
type slowForge struct {
	port.TicketBackend
	mu            sync.Mutex
	current, peak int
	reads         atomic.Int32
	down          bool
	// onGet s'exécute au début de la première lecture.
	onGet func()
}

func (f *slowForge) Get(ctx context.Context, ref model.TicketRef) (*model.Ticket, error) {
	f.reads.Add(1)
	f.mu.Lock()
	f.current++
	f.peak = max(f.peak, f.current)
	hook := f.onGet
	f.onGet = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	defer func() {
		f.mu.Lock()
		f.current--
		f.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(10 * time.Millisecond):
	}
	if f.down {
		return nil, errors.New("indisponible")
	}
	status := model.TicketStatusOpen
	if ref == "1" {
		status = model.TicketStatusClosed
	}
	return &model.Ticket{Ref: ref, Title: "Ticket " + string(ref), Status: status}, nil
}

const ticketCountTotal = 20

func newTicketCountHandlers(t *testing.T) (*Handlers, *slowForge) {
	t.Helper()
	db, err := gormrepo.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	mappings := gormrepo.NewTicketMappingRepository(db)
	for i := range ticketCountTotal {
		m := &model.TicketMapping{ProjectID: "p", TicketBackendID: "f", Ref: model.TicketRef(fmt.Sprint(i + 1)), RequesterID: 1}
		if err := mappings.Save(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
	rules := []model.MembershipRule{{Pattern: "*@example.test", Role: model.RoleUser}}
	projects := map[model.ProjectID]model.Project{
		"p":    {ID: "p", Name: "P", TicketBackend: "f", Membership: rules},
		"chat": {ID: "chat", Name: "Chat", Membership: rules},
	}
	forge := &slowForge{}
	return &Handlers{
		Registry: &registry.Registry{ProjectByID: projects},
		TicketService: service.NewTicketService(map[model.TicketBackendID]port.TicketBackend{"f": forge}, nil, mappings,
			gormrepo.NewSessionRepository(db), projects, nil, nil),
		TicketCardsCache: NewTicketCardsCache(),
		Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, forge
}

func requestTicketCount(ctx context.Context, h *Handlers, slug string) *httptest.ResponseRecorder {
	user := &model.User{ID: 1, Email: "camille@example.test"}
	r := httptest.NewRequest(http.MethodGet, "/projects/"+slug+"/tickets/count", nil).WithContext(auth.WithIdentity(ctx, user))
	r.SetPathValue("slug", slug)
	w := httptest.NewRecorder()
	h.TicketCount(w, r)
	return w
}

func TestTicketCount(t *testing.T) {
	h, forge := newTicketCountHandlers(t)
	ctx := context.Background()

	if w := requestTicketCount(ctx, h, "chat"); w.Code != http.StatusNotFound {
		t.Errorf("projet sans tickets : statut %d", w.Code)
	}

	// Page quittée pendant la lecture : rien n'est gardé de ce qui manque.
	cancelled, cancel := context.WithCancel(ctx)
	forge.onGet = cancel
	requestTicketCount(cancelled, h, "p")
	if n := h.TicketCardsCache.Len(); n != 0 || cancelled.Err() == nil {
		t.Errorf("%d liste gardée après une lecture interrompue", n)
	}

	w := requestTicketCount(ctx, h, "p")
	if want := fmt.Sprint(ticketCountTotal - 1); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), ">"+want+"<") {
		t.Errorf("statut %d, pastille %q, attendu %s", w.Code, w.Body.String(), want)
	}
	if forge.peak < 2 || forge.peak > ticketFetchConcurrency {
		t.Errorf("%d lectures simultanées, borne %d", forge.peak, ticketFetchConcurrency)
	}

	// Ordre conservé malgré des lectures simultanées, et servi par le cache.
	reads := forge.reads.Load()
	mappings, err := h.TicketService.ListForUser(ctx, "p", &model.User{ID: 1}, model.RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	cards, err := h.ticketCards(ctx, "p", h.Registry.ProjectByID["p"], &model.User{ID: 1}, model.RoleUser, "3")
	if err != nil || len(cards) != len(mappings) {
		t.Fatalf("%d cartes, erreur = %v", len(cards), err)
	}
	for i, c := range cards {
		if ref := string(mappings[i].Ref); c.TicketRef != ref || c.Title != "Ticket "+ref || c.Selected != (ref == "3") {
			t.Errorf("carte %d = %+v, attendu le ticket %s", i, c, ref)
		}
	}
	if forge.reads.Load() != reads {
		t.Error("cache ignoré")
	}
}

func TestTicketCountBackendDown(t *testing.T) {
	h, forge := newTicketCountHandlers(t)
	forge.down = true
	if w := requestTicketCount(context.Background(), h, "p"); w.Code != http.StatusOK {
		t.Errorf("statut %d", w.Code)
	}
}
