// Package service contient la logique métier (cas d'usage) d'edecán. Toute
// autorisation par session/projet/rôle est vérifiée ici — jamais uniquement
// côté UI (cf. PLAN.md §Phase 1, points d'attention sécurité ; SPEC §Sécurité).
package service

import (
	"context"
	"errors"

	"edecan/internal/core/model"
	"edecan/internal/core/port"
)

// ErrNotFound signale une ressource absente (session, projet, ticket mappé).
var ErrNotFound = errors.New("ressource introuvable")

// ErrForbidden signale une violation du cloisonnement par utilisateur/rôle.
var ErrForbidden = errors.New("accès refusé")

// ErrSessionHasTicket signale qu'une session ayant déjà donné lieu à un
// ticket ne peut pas être supprimée — elle fait partie du fil d'audit du
// ticket (cf. ChatService.DeleteSession).
var ErrSessionHasTicket = errors.New("session liée à un ticket")

// ErrEmptyTitle signale une tentative de donner un titre vide à une session.
var ErrEmptyTitle = errors.New("titre vide")

// ErrAttachmentsUnavailable signale une tentative de joindre un fichier alors
// qu'aucun magasin de pièces jointes n'est configuré (server.chat_media_store).
// L'interface n'offre alors pas la sélection de fichiers : cette erreur ne
// répond qu'à une requête forgée.
var ErrAttachmentsUnavailable = errors.New("pièces jointes indisponibles")

// sessionVisibleTo applique la règle d'accès commune aux contenus attachés à
// une session — médias produits par les outils comme fichiers joints par
// l'utilisateur : son propriétaire y accède, et quiconque dispose du lien
// lorsque la conversation est partagée publiquement. Sans cette seconde
// branche, une conversation partagée afficherait des images cassées et des
// liens morts au milieu d'un texte, lui, public.
//
// viewer nil correspond à une consultation non authentifiée.
func sessionVisibleTo(ctx context.Context, sessions port.SessionRepository, shares port.ShareRepository, sessionID model.SessionID, viewer *model.User) (bool, error) {
	if viewer != nil {
		sess, err := sessions.FindByID(ctx, sessionID)
		if err != nil {
			return false, err
		}
		if sess != nil && sess.UserID == viewer.ID {
			return true, nil
		}
	}

	share, err := shares.FindActiveBySession(ctx, sessionID)
	if err != nil {
		return false, err
	}
	return share != nil && share.IsActive(), nil
}

// getOwnedSession charge la session sessionID et vérifie qu'elle appartient
// à userID — le cloisonnement ne doit jamais reposer sur un filtrage
// applicatif a posteriori (cf. PLAN.md §Phase 1).
func getOwnedSession(ctx context.Context, sessions port.SessionRepository, sessionID model.SessionID, userID model.UserID) (*model.Session, error) {
	sess, err := sessions.FindByID(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, ErrNotFound
	}
	if sess.UserID != userID {
		return nil, ErrForbidden
	}
	return sess, nil
}
