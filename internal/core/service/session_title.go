package service

import (
	"context"
	"fmt"

	"edecan/internal/core/model"
)

// Bornes de ce qui est transmis au modèle pour titrer une conversation : le
// sujet se lit dans les premiers échanges, et cet appel s'ajoute à chaque
// nouvelle conversation — il doit rester bref.
const (
	titleMaxMessages     = 4
	titleMaxMessageRunes = 1500
)

// EnsureTitle retourne le titre de la session, en le faisant rédiger par
// l'agent si elle n'en a pas encore et qu'une première réponse a été donnée.
// Retourne une chaîne vide s'il est trop tôt pour titrer, ou si le modèle n'a
// rien proposé d'exploitable.
//
// Un titre existant n'est jamais remplacé, y compris s'il a été saisi pendant
// la rédaction : c'est alors lui qui est retourné.
func (s *ChatService) EnsureTitle(ctx context.Context, sessionID model.SessionID, userID model.UserID) (string, error) {
	sess, err := getOwnedSession(ctx, s.sessions, sessionID, userID)
	if err != nil {
		return "", err
	}
	if sess.Title != "" {
		return sess.Title, nil
	}

	all, err := s.messages.ListBySession(ctx, sessionID)
	if err != nil {
		return "", err
	}
	history := titleContext(all)
	if history == nil {
		return "", nil
	}

	_, agent, chatAgent, err := s.projectAgent(sess.ProjectID)
	if err != nil {
		return "", err
	}
	suggested, err := chatAgent.SuggestTitle(ctx, agent, history)
	if err != nil {
		return "", err
	}
	title := model.NormalizeSessionTitle(suggested)
	if title == "" {
		return "", nil
	}

	saved, err := s.sessions.SetTitle(ctx, sessionID, userID, title, true)
	if err != nil {
		return "", err
	}
	if saved {
		return title, nil
	}
	sess, err = getOwnedSession(ctx, s.sessions, sessionID, userID)
	if err != nil {
		return "", err
	}
	return sess.Title, nil
}

// titleContext retient les premiers échanges visibles de la conversation,
// raccourcis. Retourne nil tant que l'agent n'a pas répondu.
func titleContext(all []*model.Message) []model.Message {
	history := make([]model.Message, 0, titleMaxMessages)
	answered := false
	for _, m := range all {
		if len(history) == titleMaxMessages {
			break
		}
		if m.IsToolTurn() || (m.Role != model.MessageRoleUser && m.Role != model.MessageRoleAssistant) {
			continue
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

// SessionTitle retourne de quoi nommer la session à l'écran (cf.
// model.Session.DisplayTitle), ou une chaîne vide si elle n'a encore ni titre
// ni question.
func (s *ChatService) SessionTitle(ctx context.Context, sessionID model.SessionID, userID model.UserID) (string, error) {
	sess, err := getOwnedSession(ctx, s.sessions, sessionID, userID)
	if err != nil {
		return "", err
	}
	if sess.Title != "" {
		return sess.Title, nil
	}
	messages, err := s.messages.ListBySession(ctx, sessionID)
	if err != nil {
		return "", err
	}
	for _, m := range messages {
		if m.Role == model.MessageRoleUser && m.Content != "" {
			return model.NormalizeSessionTitle(m.Content), nil
		}
	}
	return "", nil
}
