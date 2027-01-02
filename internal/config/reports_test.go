package config

import (
	"strings"
	"testing"
)

func TestReports(t *testing.T) {
	valid := func() *Config {
		cfg := baseValidConfigAvecBackend()
		cfg.Server.BaseURL = "https://edecan.test"
		cfg.MagicLink = MagicLinkConfig{From: "a@example.test", SMTP: SMTPConfig{Host: "smtp", Port: 25}}
		cfg.Reports = ReportsConfig{Enabled: true, Recipients: []string{"admin@example.test"}, Readers: []string{"*@example.test"}}
		return cfg
	}
	cfg := valid()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.ReportSender(); got.From != "a@example.test" || got.SMTP.Host != "smtp" || got.RetentionDays != DefaultReportRetentionDays {
		t.Errorf("réglages repris de magic_link = %+v", got)
	}
	cfg.Notifications.From = "b@example.test"
	if got := cfg.ReportSender(); got.From != "b@example.test" {
		t.Errorf("expéditeur repris de notifications = %q", got.From)
	}

	for want, alter := range map[string]func(*Config){
		"base_url":       func(c *Config) { c.Server.BaseURL = "" },
		"recipients est": func(c *Config) { c.Reports.Recipients = nil },
		"adresse":        func(c *Config) { c.Reports.Recipients = []string{"Admin <admin@example.test>"} },
		"en double":      func(c *Config) { c.Reports.Recipients = []string{"a@example.test", "A@example.test"} },
		"motif":          func(c *Config) { c.Reports.Readers = []string{"[a"} },
		"from est":       func(c *Config) { c.MagicLink.From = "" },
		"smtp.host":      func(c *Config) { c.MagicLink.SMTP = SMTPConfig{} },
		"retention_days": func(c *Config) { c.Reports.RetentionDays = -1 },
	} {
		cfg := valid()
		alter(cfg)
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s : erreur = %v", want, err)
		}
	}
}
