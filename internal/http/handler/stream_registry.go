package handler

import (
	"context"
	"sync"

	"edecan/internal/core/model"
)

// streamRegistry garde la trace des générations en cours, indexées par session,
// afin qu'une requête HTTP distincte (le bouton « Arrêter ») puisse interrompre
// le flux SSE ouvert par une autre. Le zéro est utilisable : la carte est créée
// à la première inscription.
//
// L'état est purement en mémoire, donc local au processus — cohérent avec le
// monolithe (le flux à interrompre est nécessairement servi par cette
// instance). Une session ne porte qu'une génération à la fois côté UI (le
// composer est bloqué pendant la réponse) ; si une seconde s'ouvre malgré tout,
// elle supplante la précédente, qui est annulée.
type streamRegistry struct {
	mu     sync.Mutex
	active map[model.SessionID]*activeStream
}

// activeStream est la poignée d'une génération en cours. stopped distingue
// l'arrêt demandé par l'utilisateur d'une annulation subie (délai dépassé,
// client déconnecté, erreur du fournisseur) : le premier conserve ce qui a été
// produit, les autres non.
type activeStream struct {
	cancel context.CancelFunc
	// done est clos par end, une fois le flux entièrement terminé — donc après
	// que sa réponse a été persistée. C'est ce qui permet à un appelant de
	// s'assurer qu'aucune écriture de cette génération ne surviendra plus
	// (cf. wait).
	done    chan struct{}
	mu      sync.Mutex
	stopped bool
}

// stoppedByUser indique que cette génération a été interrompue à la demande de
// l'utilisateur.
func (s *activeStream) stoppedByUser() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// wait bloque jusqu'à la fin effective de la génération, ou jusqu'à
// l'annulation de ctx (le contexte de la requête appelante en borne donc
// naturellement l'attente). Une génération annulée sort de sa boucle sans
// attendre le fournisseur : l'attente est brève.
func (s *activeStream) wait(ctx context.Context) {
	select {
	case <-s.done:
	case <-ctx.Done():
	}
}

// current retourne la génération en cours pour sessionID, ou nil s'il n'y en a
// pas. Contrairement à stop, elle ne l'interrompt pas : l'appelant veut
// seulement savoir sur quoi attendre (cf. activeStream.wait).
func (r *streamRegistry) current(sessionID model.SessionID) *activeStream {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[sessionID]
}

// begin inscrit une nouvelle génération pour sessionID et annule celle qu'elle
// remplace le cas échéant.
func (r *streamRegistry) begin(sessionID model.SessionID, cancel context.CancelFunc) *activeStream {
	stream := &activeStream{cancel: cancel, done: make(chan struct{})}

	r.mu.Lock()
	previous := r.active[sessionID]
	if r.active == nil {
		r.active = make(map[model.SessionID]*activeStream)
	}
	r.active[sessionID] = stream
	r.mu.Unlock()

	if previous != nil {
		previous.cancel()
	}
	return stream
}

// end signale la fin de la génération et la désinscrit — à condition qu'elle
// soit toujours celle en cours pour cette session : sans cette garde, un flux
// qui se termine tardivement effacerait l'inscription de son successeur,
// rendant ce dernier impossible à arrêter. À appeler une fois par flux, en
// dernier (defer), une fois sa réponse persistée.
func (r *streamRegistry) end(sessionID model.SessionID, stream *activeStream) {
	r.mu.Lock()
	if r.active[sessionID] == stream {
		delete(r.active, sessionID)
	}
	r.mu.Unlock()

	close(stream.done)
}

// stop interrompt la génération en cours pour sessionID et retourne sa poignée,
// sur laquelle l'appelant peut attendre la fin effective (cf. activeStream.wait)
// lorsqu'il s'apprête à réécrire l'historique. Retourne nil s'il n'y a rien à
// arrêter — cas bénin : le flux vient de se terminer de lui-même.
func (r *streamRegistry) stop(sessionID model.SessionID) *activeStream {
	r.mu.Lock()
	stream := r.active[sessionID]
	r.mu.Unlock()

	if stream == nil {
		return nil
	}

	stream.mu.Lock()
	stream.stopped = true
	stream.mu.Unlock()

	stream.cancel()
	return stream
}
