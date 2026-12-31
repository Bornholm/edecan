// Package textsearch compare des textes comme le ferait un lecteur : sans
// distinguer majuscules, accents, ligatures ni apostrophes typographiques.
package textsearch

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Bornes d'une recherche, dont la requête SQL a une condition par mot (cf. Match).
// Les mots au-delà de la borne sont ignorés, donc pas exigés des résultats.
const (
	maxQueryRunes = 200
	maxWords      = 8
)

var ligatures = map[rune]string{'œ': "oe", 'æ': "ae", 'ß': "ss", '’': "'", '‘': "'", '\u00a0': " ", '\u202f': " "}

// Fold ramène s à sa forme de comparaison.
func Fold(s string) string {
	folded, _ := fold(s, false)
	return folded
}

// fold retourne la forme de comparaison de s et, avec withOffsets, la position
// dans s de l'origine de chacun de ses octets, suivie de len(s).
func fold(s string, withOffsets bool) (string, []int) {
	out := make([]byte, 0, len(s))
	var offsets []int
	if withOffsets {
		offsets = make([]int, 0, len(s)+1)
	}
	for i, r := range s {
		start := len(out)
		switch {
		case r < utf8.RuneSelf:
			if 'A' <= r && r <= 'Z' {
				r += 'a' - 'A'
			}
			out = append(out, byte(r))
		case int(r) < len(latin):
			out = append(out, latin[r]...)
		default:
			out = append(out, foldRune(r)...)
		}
		if withOffsets {
			for range len(out) - start {
				offsets = append(offsets, i)
			}
		}
	}
	if withOffsets {
		offsets = append(offsets, len(s))
	}
	return string(out), offsets
}

// latin est calculée d'avance pour les lettres accentuées des langues
// européennes : une recherche parcourt tous les messages de l'utilisateur, et la
// décomposition Unicode en serait l'essentiel du coût.
var latin = func() (table [0x180]string) {
	for r := range table {
		table[r] = foldRune(rune(r))
	}
	return table
}()

func foldRune(r rune) string {
	r = unicode.ToLower(r)
	if replacement, ok := ligatures[r]; ok {
		return replacement
	}
	var out strings.Builder
	for _, d := range norm.NFD.String(string(r)) {
		if !unicode.Is(unicode.Mn, d) {
			out.WriteRune(d)
		}
	}
	return out.String()
}

// Words découpe une recherche en mots distincts, sous leur forme de comparaison.
func Words(query string) []string {
	if runes := []rune(query); len(runes) > maxQueryRunes {
		query = string(runes[:maxQueryRunes])
	}
	var words []string
	seen := map[string]bool{}
	for _, word := range strings.Fields(Fold(query)) {
		if len(words) == maxWords {
			break
		}
		if !seen[word] {
			seen[word] = true
			words = append(words, word)
		}
	}
	return words
}

// Match indique lesquels des mots, au plus 64, figurent dans text : le bit i vaut
// pour words[i].
func Match(text string, words []string) int64 {
	folded := Fold(text)
	var mask int64
	for i, word := range words {
		if strings.Contains(folded, word) {
			mask |= 1 << i
		}
	}
	return mask
}

// Around retourne le passage de text qui entoure le premier des mots trouvés,
// avec margin caractères de part et d'autre, ou "" si aucun n'y figure.
func Around(text string, words []string, margin int) string {
	folded, offsets := fold(text, true)
	first := firstIndex(folded, words)
	if first < 0 {
		return ""
	}
	from := offsets[first]
	to := from
	for i := 0; i < margin && from > 0; i++ {
		_, size := utf8.DecodeLastRuneInString(text[:from])
		from -= size
	}
	for i := 0; i < margin && to < len(text); i++ {
		_, size := utf8.DecodeRuneInString(text[to:])
		to += size
	}
	return text[from:to]
}

// firstIndex retourne la position dans folded du premier des mots, ou -1.
func firstIndex(folded string, words []string) int {
	first := -1
	for _, word := range words {
		if i := strings.Index(folded, word); i >= 0 && (first < 0 || i < first) {
			first = i
		}
	}
	return first
}

// Segment est un morceau de texte, Match indiquant qu'il répond à la recherche.
type Segment struct {
	Text  string
	Match bool
}

// markup regroupe les signes Markdown sans intérêt dans un extrait d'une ligne.
var markup = strings.NewReplacer("*", "", "`", "", "#", "", "|", " ")

// Snippet extrait de text environ length caractères autour du premier mot trouvé,
// et y repère tous les mots. Retourne nil si aucun n'y figure.
func Snippet(text string, words []string, length int) []Segment {
	raw := text
	text, first := findFirst(markup.Replace(raw), words)
	if first < 0 {
		// Le mot cherché contient peut-être l'un des signes retirés (« c# »).
		text, first = findFirst(raw, words)
	}
	if first < 0 {
		return nil
	}

	// Un quart de l'extrait avant le mot, le reste après.
	runes := []rune(text)
	at := utf8.RuneCountInString(text[:first])
	from := max(0, min(at-length/4, len(runes)-length))
	to := min(from+length, len(runes))
	if from > 0 {
		// Reprend au début d'un mot.
		for i := from; i < at; i++ {
			if runes[i] == ' ' {
				from = i + 1
				break
			}
		}
	}

	segments := Highlight(string(runes[from:to]), words)
	if from > 0 {
		segments = append([]Segment{{Text: "…"}}, segments...)
	}
	if to < len(runes) {
		segments = append(segments, Segment{Text: "…"})
	}
	return segments
}

// findFirst ramène text à une ligne et y cherche le premier des mots, dont il
// retourne la position, ou -1.
func findFirst(text string, words []string) (string, int) {
	text = strings.Join(strings.Fields(text), " ")
	folded, offsets := fold(text, true)
	first := firstIndex(folded, words)
	if first < 0 {
		return text, -1
	}
	return text, offsets[first]
}

// Highlight découpe text en segments, ceux qui répondent à l'un des mots étant
// repérés.
func Highlight(text string, words []string) []Segment {
	folded, offsets := fold(text, true)
	var segments []Segment
	last := 0
	for pos := 0; pos < len(folded); {
		start, end := -1, -1
		for _, word := range words {
			if i := strings.Index(folded[pos:], word); i >= 0 {
				i += pos
				if start < 0 || i < start || (i == start && i+len(word) > end) {
					start, end = i, i+len(word)
				}
			}
		}
		if start < 0 {
			break
		}
		// La fin est la position du caractère suivant : un caractère d'origine
		// peut en donner plusieurs (œ) ou être suivi d'accents combinants.
		from, to := offsets[start], offsets[end]
		if last := offsets[end-1]; to == last {
			_, size := utf8.DecodeRuneInString(text[last:])
			to = last + size
		}
		if from < last {
			from = last
		}
		if from > last {
			segments = append(segments, Segment{Text: text[last:from]})
		}
		if to > from {
			segments = append(segments, Segment{Text: text[from:to], Match: true})
			last = to
		}
		pos = end
	}
	if last < len(text) {
		segments = append(segments, Segment{Text: text[last:]})
	}
	return segments
}
