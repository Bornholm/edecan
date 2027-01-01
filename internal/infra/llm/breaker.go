package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/bornholm/genai/llm"
	"github.com/revrost/go-openrouter"
)

// errProviderSuspended est rendue sans appeler le fournisseur, tant qu'il est
// tenu pour indisponible.
var errProviderSuspended = errors.New("fournisseur LLM en échec répété, appels suspendus")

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
	// maxFailures atteint.
	retryAt time.Time
}

func newBreaker(client llm.Client, maxFailures int, pause time.Duration) *breaker {
	return &breaker{Client: client, maxFailures: maxFailures, pause: pause}
}

// ChatCompletion implémente llm.Client.
func (b *breaker) ChatCompletion(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	if !b.allow() {
		return nil, errProviderSuspended
	}
	resp, err := b.Client.ChatCompletion(ctx, funcs...)
	b.record(err)
	return resp, err
}

// ChatCompletionStream implémente llm.Client. Le résultat n'est connu qu'à la
// fin du flux : les fragments sont relayés pour l'observer.
func (b *breaker) ChatCompletionStream(ctx context.Context, funcs ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	if !b.allow() {
		return nil, errProviderSuspended
	}
	stream, err := b.Client.ChatCompletionStream(ctx, funcs...)
	if err != nil {
		b.record(err)
		return nil, err
	}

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
				b.record(err)
			}
			select {
			case out <- chunk:
			case <-ctx.Done():
				if !known {
					b.record(ctx.Err())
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
			b.record(err)
		}
	}()
	return out, nil
}

// allow indique si un appel peut partir. Après une pause, un seul est permis : le
// suivant attend son résultat, ou une nouvelle pause.
func (b *breaker) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failures < b.maxFailures {
		return true
	}
	now := time.Now()
	if now.Before(b.retryAt) {
		return false
	}
	b.retryAt = now.Add(b.pause)
	return true
}

// record tient compte du résultat d'un appel.
func (b *breaker) record(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case errors.Is(err, context.Canceled):
		// L'utilisateur est parti : rien n'est su du fournisseur. Si c'était
		// l'appel d'essai, le suivant le remplace.
		b.retryAt = time.Time{}
	case err == nil, isRequestRefused(err):
		b.failures = 0
	default:
		b.failures++
		b.retryAt = time.Now().Add(b.pause)
	}
}

// isRequestRefused indique que le fournisseur a répondu, mais refusé cette
// demande-là (4xx). Une limite de débit ou un délai dépassé sont des pannes.
func isRequestRefused(err error) bool {
	status, _ := openrouter.HTTPStatusCode(err)
	var httpErr *llm.HTTPError
	if errors.As(err, &httpErr) {
		status = httpErr.StatusCode
	}
	return status >= 400 && status < 500 && status != http.StatusTooManyRequests && status != http.StatusRequestTimeout
}
