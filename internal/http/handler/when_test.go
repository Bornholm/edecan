package handler

import (
	"context"
	"testing"
	"time"

	"golang.org/x/text/language"

	"edecan/internal/i18n"
)

func TestFormatWhen(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.Local)
	tests := []struct {
		at             time.Time
		period, fr, en string
	}{
		{time.Date(2026, 1, 5, 0, 0, 0, 0, time.Local), periodToday, "00:00", "12:00 AM"},
		// Horloges décalées : une date à venir est rangée avec aujourd'hui.
		{time.Date(2026, 1, 5, 9, 5, 0, 0, time.Local), periodToday, "09:05", "9:05 AM"},
		{time.Date(2026, 1, 6, 0, 10, 0, 0, time.Local), periodToday, "00:10", "12:10 AM"},
		{time.Date(2026, 1, 4, 23, 59, 0, 0, time.Local), periodWeek, "dim. 4 janv.", "Sun, Jan 4"},
		{time.Date(2025, 12, 29, 8, 0, 0, 0, time.Local), periodWeek, "lun. 29 déc.", "Mon, Dec 29"},
		{time.Date(2025, 12, 28, 23, 0, 0, 0, time.Local), periodOlder, "28 déc. 2025", "Dec 28, 2025"},
	}
	fr := i18n.WithLanguage(context.Background(), language.French)
	en := i18n.WithLanguage(context.Background(), language.English)
	for _, tc := range tests {
		if got := period(now, tc.at); got != tc.period {
			t.Errorf("%v : période = %q, attendu %q", tc.at, got, tc.period)
		}
		if got := formatWhen(fr, now, tc.at); got != tc.fr {
			t.Errorf("%v : fr = %q, attendu %q", tc.at, got, tc.fr)
		}
		if got := formatWhen(en, now, tc.at); got != tc.en {
			t.Errorf("%v : en = %q, attendu %q", tc.at, got, tc.en)
		}
	}
	es := i18n.WithLanguage(context.Background(), language.Spanish)
	if got := formatWhen(es, now, time.Date(2026, 1, 4, 12, 0, 0, 0, time.Local)); got != "dom. 4 ene." {
		t.Errorf("es = %q", got)
	}
	// Une date du même an, hors des sept derniers jours, se passe de l'année.
	if got := formatWhen(fr, time.Date(2026, 6, 1, 9, 0, 0, 0, time.Local), now); got != "5 janv." {
		t.Errorf("même année : %q", got)
	}
}
