package config

import (
	"strings"
	"testing"
)

// Un backend de tickets est toujours un outil distant : un stockage interne à
// edecán n'est pas un type admis, et doit être refusé dès le chargement.
func TestValidateTicketBackendType(t *testing.T) {
	if err := baseValidConfigAvecBackend().Validate(); err != nil {
		t.Fatalf("configuration de référence refusée : %v", err)
	}

	cfg := baseValidConfigAvecBackend()
	cfg.TicketBackends[0].Type = "sqlite"
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), `type "sqlite" inconnu`) {
		t.Fatalf("erreur = %v, attendu le refus du type sqlite", err)
	}
}
