package service

import (
	"context"

	"edecan/internal/core/model"
)

// MaxSearchResults borne le nombre de sessions retournées par une recherche :
// au delà, mieux vaut un mot de plus qu'une liste à parcourir.
const MaxSearchResults = 50

// SearchSessions retourne les sessions de l'utilisateur dans le projet qui
// répondent à tous les mots (cf. textsearch.Words), et indique s'il y en a plus
// que la borne.
func (s *ChatService) SearchSessions(ctx context.Context, projectID model.ProjectID, userID model.UserID, words []string) (matches []*model.SessionMatch, more bool, err error) {
	matches, err = s.sessions.SearchByUserAndProject(ctx, userID, projectID, words, MaxSearchResults+1)
	if len(matches) > MaxSearchResults {
		return matches[:MaxSearchResults], true, err
	}
	return matches, false, err
}
