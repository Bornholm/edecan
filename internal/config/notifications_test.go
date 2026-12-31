package config

import (
	"strings"
	"testing"

	"edecan/internal/i18n"
)

func TestNotifications(t *testing.T) {
	cfg := baseValidConfigAvecBackend()
	cfg.Server.BaseURL = "https://edecan.test"
	cfg.Notifications.Enabled = true
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "from est requis") {
		t.Errorf("sans expéditeur : erreur = %v", err)
	}

	cfg.MagicLink = MagicLinkConfig{From: "a@example.test", FromName: i18n.Static("A"), SMTP: SMTPConfig{Host: "smtp", Port: 25}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("réglages repris de magic_link : erreur = %v", err)
	}
	if got := cfg.NotificationSender(); got.From != "a@example.test" || got.SMTP.Host != "smtp" || got.FromName.Empty() || got.PollIntervalSeconds != DefaultPollIntervalSeconds {
		t.Errorf("expéditeur = %+v", got)
	}

	cfg.Notifications.From = "b@example.test"
	cfg.Notifications.SMTP = SMTPConfig{Host: "autre", Port: 25, Encryption: "ssl"}
	if got := cfg.NotificationSender(); got.From != "b@example.test" || got.SMTP.Host != "autre" {
		t.Errorf("expéditeur = %+v", got)
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "smtp.encryption") {
		t.Errorf("chiffrement inconnu : erreur = %v", err)
	}
}
