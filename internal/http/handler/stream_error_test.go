package handler

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"edecan/internal/core/port"
)

func TestFriendlyStreamErrorShowsProviderMessage(t *testing.T) {
	ctx := context.Background()
	cause := errors.New("http 403")
	err := fmt.Errorf("complétion: %w", &port.ProviderError{Message: "Requête refusée", Err: cause})
	if got := friendlyStreamError(ctx, err); got != "Requête refusée" {
		t.Errorf("message = %q", got)
	}
	if got := friendlyStreamError(ctx, cause); got == "http 403" || got == "" {
		t.Errorf("erreur sans explication : message = %q", got)
	}
}
