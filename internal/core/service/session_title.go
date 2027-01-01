package service

import (
	"context"
	"fmt"
	"slices"

	"edecan/internal/core/model"
)

// Bornes de ce qui est transmis au modèle pour titrer une conversation : le
// sujet se lit dans les premiers échanges, et cet appel s'ajoute à chaque
// nouvelle conversation — il doit rester bref.
const (
	titleMaxMessages     = 4
	titleMaxMessageRunes = 1500
	// titleMaxAttempts borne les reprises quand la question est corrigée pendant
	// la rédaction.
	titleMaxAttempts = 3
)

// EnsureTitle retourne le titre de la session, en le faisant rédiger par
// l'agent si elle n'en a pas encore et qu'une première réponse a été donnée.
// Retourne une chaîne vide s'il est trop tôt pour titrer, ou si le modèle n'a
// rien proposé d'exploitable.
//
// Un titre existant n'est jamais remplacé ici (cf. dropStaleTitle), y compris s'il a été saisi pendant
// la rédaction : c'est alors lui qui est retourné.
func (s *ChatService) EnsureTitle(ctx context.Context, sessionID model.SessionID, userID model.UserID) (string, error) {
	sess, err := getOwnedSession(ctx, s.sessions, sessionID, userID)
	if err != nil {
		return "", err
	}
	if sess.Title != "" {
		return sess.Title, nil
	}

	// Deux onglets, ou une page rechargée pendant la rédaction, demandent le
	// même titre : le second appel attend le premier au lieu de payer une
	// seconde génération.
	done := make(chan struct{})
	if running, busy := s.titling.LoadOrStore(sessionID, done); busy {
		select {
		case <-running.(chan struct{}):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return s.storedTitle(ctx, sessionID, userID)
	}
	defer func() {
		s.titling.Delete(sessionID)
		close(done)
	}()
	// Une rédaction a pu s'achever entre la première lecture et ce point.
	if title, err := s.storedTitle(ctx, sessionID, userID); err != nil || title != "" {
		return title, err
	}

	_, agent, chatAgent, err := s.projectAgent(sess.ProjectID)
	if err != nil {
		return "", err
	}
	// Une question corrigée pendant la rédaction la fait reprendre sur la
	// nouvelle : une demande arrivée entre-temps n'attend que celle-ci.
	for range titleMaxAttempts {
		all, err := s.messages.ListBySession(ctx, sessionID)
		if err != nil {
			return "", err
		}
		history := titleContext(all)
		if history == nil {
			return "", nil
		}
		suggested, err := chatAgent.SuggestTitle(ctx, agent, history)
		if err != nil {
			return "", err
		}
		title := model.NormalizeSessionTitle(suggested)
		if title == "" {
			return "", nil
		}
		current, err := s.saveAutoTitle(ctx, sessionID, userID, title, history)
		if err != nil {
			return "", err
		}
		if current {
			return s.storedTitle(ctx, sessionID, userID)
		}
	}
	return "", nil
}

// saveAutoTitle enregistre le titre rédigé à partir de history, sauf si un autre
// a été saisi. Retourne faux, sans rien enregistrer, si ces échanges ont été
// réécrits depuis.
func (s *ChatService) saveAutoTitle(ctx context.Context, sessionID model.SessionID, userID model.UserID, title string, history []model.Message) (bool, error) {
	s.titleMu.Lock()
	defer s.titleMu.Unlock()

	all, err := s.messages.ListBySession(ctx, sessionID)
	if err != nil {
		return false, err
	}
	if !sameExchanges(history, titleContext(all)) {
		return false, nil
	}
	_, err = s.sessions.SetTitle(ctx, sessionID, userID, title, true)
	return err == nil, err
}

func (s *ChatService) storedTitle(ctx context.Context, sessionID model.SessionID, userID model.UserID) (string, error) {
	sess, err := getOwnedSession(ctx, s.sessions, sessionID, userID)
	if err != nil {
		return "", err
	}
	return sess.Title, nil
}

// titleContext retient les premiers échanges visibles de la conversation,
// raccourcis. Retourne nil tant que l'agent n'a pas répondu. La première réponse
// est toujours retenue : si des générations ont échoué avant elle, ce sont les
// questions qui la précèdent, et non les toutes premières, qui l'accompagnent.
func titleContext(all []*model.Message) []model.Message {
	var history []model.Message
	answered := false
	for _, m := range all {
		if m.IsToolTurn() || (m.Role != model.MessageRoleUser && m.Role != model.MessageRoleAssistant) {
			continue
		}
		if len(history) == titleMaxMessages {
			if answered {
				break
			}
			history = history[1:]
		}
		answered = answered || m.Role == model.MessageRoleAssistant
		history = append(history, model.Message{
			Role:    m.Role,
			Content: model.Truncate(m.Content, titleMaxMessageRunes),
		})
	}
	if !answered {
		return nil
	}
	return history
}

// sameExchanges indique si b commence par les échanges de a : la conversation a
// pu se poursuivre, mais pas être réécrite.
func sameExchanges(a, b []model.Message) bool {
	return len(b) >= len(a) && slices.EqualFunc(a, b[:len(a)], func(x, y model.Message) bool {
		return x.Role == y.Role && x.Content == y.Content
	})
}

// dropStaleTitle retire le titre rédigé par l'agent quand la conversation ne
// contient plus aucune réponse : il portait sur une question qui vient d'être
// réécrite. Un nouveau sera demandé après la prochaine réponse.
func (s *ChatService) dropStaleTitle(ctx context.Context, sessionID model.SessionID, userID model.UserID) error {
	s.titleMu.Lock()
	defer s.titleMu.Unlock()

	all, err := s.messages.ListBySession(ctx, sessionID)
	if err != nil {
		return err
	}
	if titleContext(all) != nil {
		return nil
	}
	return s.sessions.ClearAutoTitle(ctx, sessionID, userID)
}

// RenameSession remplace le titre de la session par celui saisi par son
// propriétaire, et retourne le titre retenu.
func (s *ChatService) RenameSession(ctx context.Context, sessionID model.SessionID, userID model.UserID, title string) (string, error) {
	title = model.NormalizeSessionTitle(title)
	if title == "" {
		return "", ErrEmptyTitle
	}
	renamed, err := s.sessions.SetTitle(ctx, sessionID, userID, title, false)
	if err != nil {
		return "", fmt.Errorf("renommage: %w", err)
	}
	if !renamed {
		return "", ErrNotFound
	}
	return title, nil
}

// SessionTitle retourne le titre de la session et, si elle n'en a pas, le début
// de sa première question, qui en tient lieu à l'écran (cf.
// model.Session.DisplayTitle). Les deux sont vides pour une session neuve.
func (s *ChatService) SessionTitle(ctx context.Context, sessionID model.SessionID, userID model.UserID) (title, excerpt string, err error) {
	title, err = s.storedTitle(ctx, sessionID, userID)
	if err != nil || title != "" {
		return title, "", err
	}
	messages, err := s.messages.ListBySession(ctx, sessionID)
	if err != nil {
		return "", "", err
	}
	for _, m := range messages {
		if m.Role == model.MessageRoleUser && m.Content != "" {
			return "", model.NormalizeSessionTitle(m.Content), nil
		}
	}
	return "", "", nil
}
