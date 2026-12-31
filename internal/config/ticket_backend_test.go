package config

import (
	"strings"
	"testing"
)

// Seuls les types qu'edecán sait construire sont admis : un autre doit être
// refusé dès le chargement, pas à la construction du registre.
func TestValidateTicketBackendType(t *testing.T) {
	if err := baseValidConfigAvecBackend().Validate(); err != nil {
		t.Fatalf("configuration de référence refusée : %v", err)
	}

	for _, kind := range []string{"sqlite", "redmine", ""} {
		cfg := baseValidConfigAvecBackend()
		cfg.TicketBackends[0].Type = kind
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), "inconnu (gitea|github)") {
			t.Errorf("type %q : erreur = %v, attendu un refus", kind, err)
		}
	}
}
