package textsearch

import (
	"slices"
	"strings"
	"testing"
)

func TestWords(t *testing.T) {
	got := Words("  L’Œuvre  ÉTÉ été e\u0301te\u0301 #12 ")
	if want := []string{"l'oeuvre", "ete", "#12"}; !slices.Equal(got, want) {
		t.Errorf("Words() = %q, attendu %q", got, want)
	}
	if n := len(Words(strings.Repeat("a b c d e f g h i j ", 50))); n != maxWords {
		t.Errorf("%d mots retenus, attendu %d", n, maxWords)
	}
}

func TestMatch(t *testing.T) {
	if got := Match("Où est l’Export ?", Words("absent export où")); got != 0b110 {
		t.Errorf("Match() = %b", got)
	}
}

// render met les segments repérés entre crochets.
func render(segments []Segment) string {
	var out strings.Builder
	for _, s := range segments {
		if s.Match {
			out.WriteString("[" + s.Text + "]")
		} else {
			out.WriteString(s.Text)
		}
	}
	return out.String()
}

func TestHighlight(t *testing.T) {
	tests := []struct{ text, query, want string }{
		{"Accès à l’Export", "acces l'export", "[Accès] à [l’Export]"},
		{"cœur", "coe", "[cœ]ur"},
		{"cœur", "co", "[cœ]ur"},
		{"cœur", "eu", "c[œu]r"},
		{"e\u0301te\u0301", "ete", "[e\u0301te\u0301]"},
		{"exportation export", "export exportation", "[exportation] [export]"},
		{"aaa", "a", "[a][a][a]"},
		{"rien", "zzz", "rien"},
		{"\xff export", "export", "\xff [export]"},
	}
	for _, tc := range tests {
		if got := render(Highlight(tc.text, Words(tc.query))); got != tc.want {
			t.Errorf("Highlight(%q, %q) = %q, attendu %q", tc.text, tc.query, got, tc.want)
		}
	}
}

func TestSnippet(t *testing.T) {
	long := strings.Repeat("avant ", 50) + "le **mot**\n\nclé " + strings.Repeat("après ", 50)
	got := render(Snippet(long, Words("cle"), 60))
	if !strings.HasPrefix(got, "…avant") || !strings.Contains(got, "le mot [clé] après") || !strings.HasSuffix(got, "…") {
		t.Errorf("Snippet() = %q", got)
	}
	if n := len([]rune(got)); n > 64 {
		t.Errorf("extrait de %d caractères", n)
	}
	if got := render(Snippet("clé courte", Words("cle"), 60)); got != "[clé] courte" {
		t.Errorf("Snippet() = %q", got)
	}
	if got := render(Snippet("Du **code** en C# ici", Words("c#"), 60)); got != "Du **code** en [C#] ici" {
		t.Errorf("Snippet() = %q", got)
	}
	if got := Snippet("rien", Words("cle"), 60); got != nil {
		t.Errorf("Snippet() = %v", got)
	}
}

func FuzzHighlight(f *testing.F) {
	f.Add("Accès cœur e\u0301", "coe e")
	f.Fuzz(func(t *testing.T, text, query string) {
		var joined strings.Builder
		for _, s := range Highlight(text, Words(query)) {
			joined.WriteString(s.Text)
		}
		if joined.String() != text {
			t.Errorf("texte altéré : %q", joined.String())
		}
		Snippet(text, Words(query), 40)
	})
}
