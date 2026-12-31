package service

import (
	"context"

	"edecan/internal/core/model"
)

// MaxSearchResults borne le nombre de sessions retournées par une recherche :
// au delà, mieux vaut un mot de plus qu'une liste à parcourir.
const MaxSearchResults = 50

// SearchSessions retourne les sessions de l'utilisateur dans le projet qui
// répondent à tous les mots (cf. textsearch.Words).
func (s *ChatService) SearchSessions(ctx context.Context, projectID model.ProjectID, userID model.UserID, words []string) ([]*model.SessionMatch, error) {
	return s.sessions.SearchByUserAndProject(ctx, userID, projectID, words, MaxSearchResults)
}
