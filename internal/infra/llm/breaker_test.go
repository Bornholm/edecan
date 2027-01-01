package llm

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bornholm/genai/llm"
	"github.com/revrost/go-openrouter"
)

// scriptedClient répond par err.
type scriptedClient struct {
	llm.Client
	err   error
	calls int
}

func (c *scriptedClient) ChatCompletion(context.Context, ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	c.calls++
	return nil, c.err
}

func (c *scriptedClient) ChatCompletionStream(context.Context, ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	c.calls++
	out := make(chan llm.StreamChunk, 1)
	if c.err != nil {
		out <- llm.NewErrorStreamChunk(c.err)
	} else {
		out <- llm.NewCompleteStreamChunk(nil)
	}
	close(out)
	return out, nil
}

// slowClient répond au bout d'une seconde.
type slowClient struct{ llm.Client }

func (slowClient) ChatCompletion(context.Context, ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	time.Sleep(time.Second)
	return nil, nil
}

func TestBreakerSuspendsOnlyOnOutage(t *testing.T) {
	for name, tc := range map[string]struct {
		err       error
		suspended bool
	}{
		"refus":             {llm.NewHTTPError(403, "hors périmètre"), false},
		"refus openrouter":  {&openrouter.APIError{HTTPStatusCode: 400}, false},
		"abandon":           {context.Canceled, false},
		"panne":             {llm.NewHTTPError(502, ""), true},
		"panne openrouter":  {&openrouter.APIError{HTTPStatusCode: 503}, true},
		"limite de débit":   {llm.RateLimitError(429, ""), true},
		"délai dépassé":     {context.DeadlineExceeded, true},
		"connexion refusée": {errors.New("connexion refusée"), true},
	} {
		for _, streaming := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, flux %t", name, streaming), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					client := &scriptedClient{err: fmt.Errorf("appel: %w", tc.err)}
					b := newBreaker(client, 5, 30*time.Second)
					call := func() error { return breakerCall(t, b, streaming) }
					for range 5 {
						if err := call(); !errors.Is(err, client.err) {
							t.Fatalf("erreur d'origine perdue : %v", err)
						}
					}
					if got := errors.Is(call(), errProviderSuspended); got != tc.suspended {
						t.Errorf("appels suspendus = %t, attendu %t", got, tc.suspended)
					}
				})
			})
		}
	}
}

func breakerCall(t *testing.T, b *breaker, streaming bool) error {
	t.Helper()
	if !streaming {
		_, err := b.ChatCompletion(t.Context())
		return err
	}
	// Comme l'agent, annule dès le dernier fragment lu.
	ctx, cancel := context.WithCancel(t.Context())
	defer synctest.Wait()
	defer cancel()
	stream, err := b.ChatCompletionStream(ctx)
	if err != nil {
		return err
	}
	return (<-stream).Error()
}

func TestBreakerRecovers(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(fmt.Sprintf("flux %t", streaming), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := &scriptedClient{err: llm.NewHTTPError(502, "")}
				b := newBreaker(client, 2, 30*time.Second)
				call := func() error { return breakerCall(t, b, streaming) }
				call()
				call()
				if call(); client.calls != 2 {
					t.Fatalf("%d appels pendant la pause, attendu 2", client.calls)
				}

				// L'essai échoue : nouvelle pause.
				time.Sleep(31 * time.Second)
				call()
				if call(); client.calls != 3 {
					t.Fatalf("%d appels après un essai en échec, attendu 3", client.calls)
				}

				// L'essai abandonné est remplacé, celui qui aboutit rétablit le service.
				time.Sleep(31 * time.Second)
				client.err = context.Canceled
				call()
				client.err = nil
				for range 3 {
					if err := call(); err != nil {
						t.Fatalf("service non rétabli : %v", err)
					}
				}
			})
		})
	}
}

func TestBreakerAllowsConcurrentCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBreaker(slowClient{}, 5, 30*time.Second)
		start := time.Now()
		var calls sync.WaitGroup
		for range 10 {
			calls.Go(func() { b.ChatCompletion(t.Context()) })
		}
		calls.Wait()
		if elapsed := time.Since(start); elapsed != time.Second {
			t.Errorf("dix appels d'une seconde en %s : traités un par un", elapsed)
		}
	})
}

// Un seul essai à la fois pendant une panne : les autres échouent tout de suite.
func TestBreakerSingleProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBreaker(slowClient{}, 1, 30*time.Second)
		b.record(false, errors.New("panne"))
		time.Sleep(31 * time.Second)
		go b.ChatCompletion(t.Context())
		synctest.Wait()
		if _, err := b.ChatCompletion(t.Context()); !errors.Is(err, errProviderSuspended) {
			t.Errorf("deuxième essai simultané : %v", err)
		}
		time.Sleep(2 * time.Second)
		if _, err := b.ChatCompletion(t.Context()); err != nil {
			t.Errorf("service non rétabli : %v", err)
		}
	})
}

// unfinishedClient ferme ses flux sans fragment final ni erreur, après content.
type unfinishedClient struct {
	llm.Client
	content string
}

func (c unfinishedClient) ChatCompletionStream(context.Context, ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	out := make(chan llm.StreamChunk, 1)
	if c.content != "" {
		out <- llm.NewStreamChunk(llm.NewStreamDelta(llm.RoleAssistant, c.content))
	}
	close(out)
	return out, nil
}

func TestBreakerStreamWithoutFinalChunk(t *testing.T) {
	for content, suspended := range map[string]bool{"": true, "Réponse": false} {
		t.Run("contenu "+content, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newBreaker(unfinishedClient{content: content}, 2, 30*time.Second)
				for range 2 {
					stream, err := b.ChatCompletionStream(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					for range stream {
					}
				}
				stream, err := b.ChatCompletionStream(t.Context())
				if got := errors.Is(err, errProviderSuspended); got != suspended {
					t.Errorf("appels suspendus = %t, attendu %t", got, suspended)
				}
				if err == nil {
					for range stream {
					}
				}
			})
		})
	}
}

// Un essai plus long que la pause reste le seul, et ce que deviennent les appels
// partis avant la suspension ne la modifie pas.
func TestBreakerSuspensionHolds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBreaker(nil, 2, 30*time.Second)
		outage := errors.New("panne")
		suspended := func(when string) {
			t.Helper()
			if _, ok := b.allow(); ok {
				t.Errorf("appel permis %s", when)
			}
		}
		b.record(false, outage)
		b.record(false, outage)

		b.record(false, context.Canceled)
		suspended("après l'abandon d'un autre appel")
		time.Sleep(20 * time.Second)
		b.record(false, outage)
		time.Sleep(11 * time.Second)
		if probe, ok := b.allow(); !probe || !ok {
			t.Fatal("pause prolongée par un échec tardif")
		}
		time.Sleep(time.Minute)
		b.record(false, context.Canceled)
		suspended("pendant un essai plus long que la pause")
		b.record(true, outage)
		suspended("après un essai en échec")
		time.Sleep(31 * time.Second)
		if probe, ok := b.allow(); !probe || !ok {
			t.Error("aucun nouvel essai après la pause")
		}
	})
}

// panickingClient panique à chaque appel.
type panickingClient struct{ llm.Client }

func (panickingClient) ChatCompletion(context.Context, ...llm.ChatCompletionOptionFunc) (llm.ChatCompletionResponse, error) {
	panic("client")
}

func (panickingClient) ChatCompletionStream(context.Context, ...llm.ChatCompletionOptionFunc) (<-chan llm.StreamChunk, error) {
	panic("client")
}

func TestBreakerSurvivesPanic(t *testing.T) {
	t.Run("appel", func(t *testing.T) { testBreakerSurvivesPanic(t, false) })
	t.Run("flux", func(t *testing.T) { testBreakerSurvivesPanic(t, true) })
}

func testBreakerSurvivesPanic(t *testing.T, streaming bool) {
	synctest.Test(t, func(t *testing.T) {
		b := newBreaker(panickingClient{}, 1, 30*time.Second)
		for range 3 {
			func() {
				defer func() {
					if recover() == nil {
						t.Error("appel suspendu pour de bon après une panique")
					}
				}()
				if streaming {
					b.ChatCompletionStream(t.Context())
				} else {
					b.ChatCompletion(t.Context())
				}
			}()
			time.Sleep(31 * time.Second)
		}
	})
}
