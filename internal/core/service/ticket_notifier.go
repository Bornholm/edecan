package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

const (
	// followUpOverlap recule le point de départ de chaque relevé : l'horloge du
	// backend n'est pas celle d'edecán, et relire un ticket déjà relevé est
	// sans effet.
	followUpOverlap = 5 * time.Minute
	// followUpMaxAge est l'ancienneté au delà de laquelle un suivi interrompu
	// repart de l'état actuel du ticket, sans rien annoncer. Réactiver les
	// notifications après une longue pause n'envoie donc pas une salve de
	// courriels périmés, et une adresse que le serveur de courriel refuse n'est
	// pas retentée indéfiniment.
	followUpMaxAge = 72 * time.Hour
)

// TicketNotifier prévient par courriel le demandeur d'un ticket quand le
// support lui répond ou clôt le ticket.
//
// Les changements sont relevés périodiquement auprès du backend plutôt que
// captés à la source : le support répond souvent dans l'outil de tickets
// lui-même, où edecán ne voit rien passer.
type TicketNotifier struct {
	backends map[model.TicketBackendID]port.TicketBackend
	mappings port.TicketMappingRepository
	users    port.UserRepository
	mailer   port.TicketUpdateMailer
	// canAccess indique si une adresse a encore accès à un projet : un ancien
	// membre ne doit plus rien recevoir de ses tickets.
	canAccess func(email string, projectID model.ProjectID) bool
	baseURL   string
	logger    *slog.Logger
	now       func() time.Time
}

func NewTicketNotifier(
	backends map[model.TicketBackendID]port.TicketBackend,
	mappings port.TicketMappingRepository,
	users port.UserRepository,
	mailer port.TicketUpdateMailer,
	canAccess func(email string, projectID model.ProjectID) bool,
	baseURL string,
	logger *slog.Logger,
) *TicketNotifier {
	return &TicketNotifier{
		backends:  backends,
		mappings:  mappings,
		users:     users,
		mailer:    mailer,
		canAccess: canAccess,
		baseURL:   strings.TrimSuffix(baseURL, "/"),
		logger:    logger,
		now:       time.Now,
	}
}

// Run relève les changements tous les interval, jusqu'à annulation de ctx.
func (n *TicketNotifier) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		n.Check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Check effectue un relevé de tous les backends. Un échec est journalisé et
// n'empêche pas les autres ; il sera repris au relevé suivant, la date de
// dernier relevé n'avançant qu'en cas de succès. Un arrêt entre l'envoi d'un
// courriel et l'enregistrement du suivi le fait donc envoyer deux fois, ce qui
// vaut mieux que jamais.
func (n *TicketNotifier) Check(ctx context.Context) {
	for id, backend := range n.backends {
		if err := n.checkBackend(ctx, id, backend); err != nil {
			n.logger.WarnContext(ctx, "suivi des tickets incomplet", "backend", id, "error", err)
		}
	}
}

func (n *TicketNotifier) checkBackend(ctx context.Context, id model.TicketBackendID, backend port.TicketBackend) error {
	mappings, err := n.mappings.ListByBackend(ctx, id)
	if err != nil || len(mappings) == 0 {
		return err
	}

	start := n.now()
	since := start
	for _, m := range mappings {
		if m.FollowUp.Status == "" {
			continue
		}
		if start.Sub(m.FollowUp.CheckedAt) > followUpMaxAge {
			// Sans date, le ticket n'a encore jamais été relevé : son demandeur l'a
			// clos avant (cf. TicketService.SetStatus).
			if !m.FollowUp.CheckedAt.IsZero() {
				n.logger.WarnContext(ctx, "suivi de ticket périmé, repris de l'état actuel", "backend", id, "ticket", m.Ref, "checked_at", m.FollowUp.CheckedAt)
			}
			if err := n.mappings.SaveFollowUp(ctx, m.ID, m.FollowUp.StatusRevision, model.TicketFollowUp{}); err != nil {
				return err
			}
			m.FollowUp = model.TicketFollowUp{StatusRevision: m.FollowUp.StatusRevision}
			continue
		}
		if m.FollowUp.CheckedAt.Before(since) {
			since = m.FollowUp.CheckedAt
		}
	}
	refs, err := backend.ListUpdatedSince(ctx, since.Add(-followUpOverlap))
	if err != nil {
		return err
	}
	updated := make(map[model.TicketRef]bool, len(refs))
	for _, ref := range refs {
		updated[ref] = true
	}

	var errs []error
	var unchanged []model.TicketMappingID
	for _, m := range mappings {
		// Un ticket antérieur à cette fonctionnalité n'a pas de suivi : son état
		// actuel sert de point de départ.
		if !updated[m.Ref] && m.FollowUp.Status != "" {
			unchanged = append(unchanged, m.ID)
			continue
		}
		if err := n.checkTicket(ctx, backend, m, start); err != nil {
			errs = append(errs, fmt.Errorf("ticket %s: %w", m.Ref, err))
		}
	}
	return errors.Join(append(errs, n.mappings.MarkChecked(ctx, unchanged, start))...)
}

func (n *TicketNotifier) checkTicket(ctx context.Context, backend port.TicketBackend, m *model.TicketMapping, at time.Time) error {
	ticket, err := backend.Get(ctx, m.Ref)
	if errors.Is(err, port.ErrTicketNotFound) {
		// Supprimé côté backend : plus rien à annoncer. Le mapping reste, c'est
		// l'utilisateur qui le retire (cf. TicketService.DeleteMapping).
		next := m.FollowUp
		next.Status, next.CheckedAt = model.TicketStatusClosed, at
		return n.mappings.SaveFollowUp(ctx, m.ID, m.FollowUp.StatusRevision, next)
	}
	if err != nil {
		return err
	}

	// Relu après le ticket : le demandeur a pu clore le sien entre-temps
	// (cf. TicketService.SetStatus).
	current, err := n.mappings.FindByRef(ctx, m.TicketBackendID, m.Ref)
	if err != nil || current == nil {
		return err
	}
	// Sans suivi au début du relevé, tout le ticket paraîtrait nouveau.
	if m.FollowUp.Status != "" {
		if err := n.notify(ctx, current, ticket); err != nil {
			return err
		}
	}
	// La révision de m, et non de current : elle précède la lecture du ticket.
	return n.mappings.SaveFollowUp(ctx, m.ID, m.FollowUp.StatusRevision, current.FollowUp.Advance(ticket, at))
}

// notify écrit au demandeur s'il y a du nouveau. Réponses et clôture relevées
// ensemble tiennent dans un seul courriel.
func (n *TicketNotifier) notify(ctx context.Context, m *model.TicketMapping, ticket *model.Ticket) error {
	comments := m.FollowUp.NewComments(ticket)
	closed := ticket.Status == model.TicketStatusClosed && m.FollowUp.Status != model.TicketStatusClosed
	if len(comments) == 0 && !closed {
		return nil
	}

	user, err := n.users.FindByID(ctx, m.RequesterID)
	if err != nil {
		return err
	}
	if user == nil || user.Email == "" || !n.canAccess(user.Email, m.ProjectID) {
		return nil
	}

	mail := port.TicketUpdateMail{
		To:     user.Email,
		Lang:   m.Lang,
		Ref:    m.Ref,
		Title:  ticket.Title,
		URL:    fmt.Sprintf("%s/projects/%s/tickets/%s", n.baseURL, url.PathEscape(string(m.ProjectID)), url.PathEscape(string(m.Ref))),
		Closed: closed,
	}
	for _, c := range comments {
		// Un commentaire déposé via edecán porte l'identité de son auteur réel ;
		// les autres ont été écrits dans l'outil de tickets, donc par le support.
		body, name, email, ok := SplitRequesterMetadata(c.Body)
		if ok && strings.EqualFold(email, user.Email) {
			continue
		}
		if !ok {
			name = c.AuthorDisplayName
		}
		mail.Replies = append(mail.Replies, port.TicketReply{Author: name, Body: body})
	}
	if len(mail.Replies) == 0 && !closed {
		return nil
	}
	return n.mailer.SendTicketUpdate(ctx, mail)
}
