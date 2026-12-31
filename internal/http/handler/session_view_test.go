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
		if h.Get("Vary") != "HX-Boosted, Cookie" || h.Get("Cache-Control") != tc.cache || (h.Get("X-Edc-Fragment") != "") != tc.want {
			t.Errorf("%s : en-têtes = %v", tc.name, h)
		}
	}
}

func TestOpenSession(t *testing.T) {
	for pageURL, want := range map[string]string{
		"https://edecan.test/projects/p/chat/12":       "12",
		"https://edecan.test/projects/p/chat/12?a=1#b": "12",
		"https://edecan.test/projects/p/chat/12/":      "12",
		"https://edecan.test/projects/p/chat":          "chat",
		"":                                             ".",
		":%zz":                                         "",
	} {
		if got := openSession(pageURL); got != want {
			t.Errorf("openSession(%q) = %q, attendu %q", pageURL, got, want)
		}
	}
}
