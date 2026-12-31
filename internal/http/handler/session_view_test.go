package handler

import (
	"net/http/httptest"
	"testing"
)

func TestBoosted(t *testing.T) {
	tests := []struct {
		name              string
		boosted, prefetch string
		want              bool
		cache             string
	}{
		{"page entière", "", "", false, ""},
		{"clic", "true", "", true, "no-store"},
		{"survol", "true", "1", true, "private, max-age=5"},
		{"survol sans fragment", "", "1", false, ""},
	}
	for _, tc := range tests {
		w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)
		r.Header.Set("HX-Boosted", tc.boosted)
		r.Header.Set("X-Edc-Prefetch", tc.prefetch)
		if got := boosted(w, r); got != tc.want {
			t.Errorf("%s : boosted = %v", tc.name, got)
		}
		h := w.Header()
		if h.Get("Vary") != "HX-Boosted" || h.Get("Cache-Control") != tc.cache || (h.Get("X-Edc-Fragment") != "") != tc.want {
			t.Errorf("%s : en-têtes = %v", tc.name, h)
		}
	}
}
