package llm

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/bornholm/genai/llm"
	"github.com/revrost/go-openrouter"
)

// errProviderSuspended est rendue sans appeler le fournisseur, tant qu'il est
// tenu pour indisponible.
var errProviderSuspended = errors.New("fournisseur LLM en échec répété, appels suspendus")

var errCallAborted = errors.New("appel au fournisseur LLM interrompu")

// breaker suspend les appels à un fournisseur durablement indisponible, pour
// échouer tout de suite au lieu de faire attendre chaque utilisateur.
//
// Il est partagé par tous les utilisateurs d'un agent, ce que celui de genai
// (llm/circuitbreaker) ne permet pas : il garde son verrou pendant l'appel, donc
// n'en laisse passer qu'un à la fois, et compte comme une panne le refus d'une
// demande, si bien que quelques questions hors sujet privaient tout le monde de
// réponse.
//
// Seules les complétions de chat sont concernées : edecán n'utilise ni Embeddings
// ni Transcription, qui atteignent le fournisseur sans ce contrôle.
type breaker struct {
	llm.Client
	maxFailures int
	pause       time.Duration

	mu       sync.Mutex
	failures int
	// retryAt est l'heure à laquelle un appel d'essai est permis, une fois
	// maxFailures atteint. probing indique que cet essai est en cours.
	retryAt time.Time
	probing bool
}

func newBreaker(client llm.Client, maxFailures int, pause time.Duration) *breaker {
	return &breaker{Client: client, maxFailures: maxFailures, pause: pause}
}

// ChatCompletion implémente llm.Client.
func (b *breaker) ChatCompletion(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	probe, ok := b.allow()
	if !ok {
		return nil, errProviderSuspended
	}
	// Noté quoi qu'il arrive : un essai dont la fin se perdrait dans une panique
	// suspendrait l'agent pour de bon.
	err := errCallAborted
	defer func() { b.record(probe, err) }()
	resp, err := b.Client.ChatCompletion(ctx, funcs...)
	return resp, err
}

// ChatCompletionStream implémente llm.Client. Le résultat n'est connu qu'à la
// fin du flux : les fragments sont relayés pour l'observer.
func (b *breaker) ChatCompletionStream(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	probe, ok := b.allow()
	if !ok {
		return nil, errProviderSuspended
	}
	opened := false
	err := errCallAborted
	defer func() {
		if !opened {
			b.record(probe, err)
		}
	}()
	stream, err := b.Client.ChatCompletionStream(ctx, funcs...)
	if err != nil {
		return nil, err
	}
	// Le résultat est désormais noté par le relais.
	opened = true

	out := make(chan llm.StreamChunk)
	go func() {
		defer close(out)
		// Noté dès que le résultat est connu : l'appelant annule ctx sitôt la
		// réponse lue, ce qui passerait ensuite pour un abandon.
		known, answered := false, false
		for chunk := range stream {
			answered = true
			if err := chunk.Error(); !known && (err != nil || chunk.IsComplete()) {
				known = true
				b.record(probe, err)
			}
			select {
			case out <- chunk:
			case <-ctx.Done():
				if !known {
					b.record(probe, ctx.Err())
				}
				return
			}
		}
		if !known {
			// Sans fragment final, une réponse reste une réponse : l'adaptateur
			// Mistral l'omet quand la consommation n'est pas connue. Un flux
			// entièrement vide, lui, est une panne.
			err := ctx.Err()
			if err == nil && !answered {
				err = io.ErrUnexpectedEOF
			}
			b.record(probe, err)
		}
	}()
	return out, nil
}

// allow indique si un appel peut partir, et s'il sert d'essai. Après une pause,
// un seul essai est permis : les autres appels attendent qu'il aboutisse. Tout
// appel permis doit être suivi de record.
func (b *breaker) allow() (probe, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failures < b.maxFailures {
		return false, true
	}
	if b.probing || time.Now().Before(b.retryAt) {
		return false, false
	}
	b.probing = true
	return true, true
}

// record tient compte du résultat d'un appel. Un délai dépassé compte comme une
// panne, même si c'est celui de l'appelant : un fournisseur qui ne répond plus ne
// se voit pas autrement.
func (b *breaker) record(probe bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if probe {
		b.probing = false
	}
	suspended := b.failures >= b.maxFailures
	switch {
	case errors.Is(err, context.Canceled):
		// L'utilisateur est parti : rien n'est su du fournisseur. Si c'était
		// l'essai, l'appel suivant le remplace.
	case err == nil, isRequestRefused(err):
		b.failures = 0
		if suspended {
			slog.Info("fournisseur LLM rétabli, reprise des appels")
		}
	case suspended && !probe:
		// Appel parti avant la suspension : il n'apprend rien de plus, et ne doit
		// pas la prolonger.
	default:
		b.failures++
		if b.failures >= b.maxFailures {
			b.retryAt = time.Now().Add(b.pause)
			slog.Warn("fournisseur LLM en échec répété, appels suspendus", "duration", b.pause, "error", err)
		}
	}
}

// isRequestRefused indique que le fournisseur a répondu, mais refusé cette
// demande-là (4xx). Une limite de débit ou un délai dépassé sont des pannes. Une
// clé invalide ou un crédit épuisé n'en sont pas ici : la réponse est immédiate,
// suspendre les appels ne ferait que masquer le message du fournisseur.
func isRequestRefused(err error) bool {
	status, _ := openrouter.HTTPStatusCode(err)
	var httpErr *llm.HTTPError
	if errors.As(err, &httpErr) {
		status = httpErr.StatusCode
	}
	return status >= 400 && status < 500 && status != http.StatusTooManyRequests && status != http.StatusRequestTimeout
}
