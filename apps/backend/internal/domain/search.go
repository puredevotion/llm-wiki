package domain

import (
	"strings"
	"unicode"
)

// Search result kinds.
const (
	SearchKindZettel = "zettel"
	SearchKindTopic  = "topic"
	SearchKindSource = "source"
	SearchKindEvent  = "event"
	// SearchKindCompany matches company profiles (name, aliases, description).
	SearchKindCompany = "company"
)

// SearchKinds lists every kind the keyword index can return, in tie-break order.
var SearchKinds = []string{SearchKindZettel, SearchKindTopic, SearchKindSource, SearchKindEvent, SearchKindCompany}

// Search modes reported on a response.
const (
	SearchModeKeyword  = "keyword"
	SearchModeHybrid   = "hybrid"
	SearchModeSemantic = "semantic"
)

// SearchResult represents a single entry in search results, enriched with metadata.
type SearchResult struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	Title     string  `json:"title"`
	Snippet   string  `json:"snippet"`
	Lifecycle string  `json:"lifecycle"`
	Score     float64 `json:"score"`
}

// SearchQuery is a keyword search request against the index.
type SearchQuery struct {
	Text  string
	Limit int
	Kinds []string // empty means all kinds
}

// WantsKind reports whether the query includes the kind.
func (q SearchQuery) WantsKind(kind string) bool {
	if len(q.Kinds) == 0 {
		return true
	}
	for _, k := range q.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

const maxSearchTerms = 12

var searchStopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an and are as at be but by did do does for from had has have how i if in into is it its not of on or so than that the their then there these they this to was we were what when where which who why will with you your
		de het een en van ik je is op te dat die in voor met niet zijn was wat hoe waarom wanneer waar wie over naar bij maar ook nog als om aan of dan er`) {
		searchStopWords[w] = true
	}
}

// ParseSearchTerms turns free user text into searchable terms. It never fails:
// any character that is not a letter or digit separates terms, so FTS5 syntax
// (quotes, hyphens, colons, parentheses, trailing *, AND/OR/NOT/NEAR) can never
// reach the MATCH parser. Stop words are dropped unless nothing else is left.
func ParseSearchTerms(text string) []string {
	raw := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	seen := map[string]bool{}
	var all, kept []string
	for _, t := range raw {
		if seen[t] {
			continue
		}
		seen[t] = true
		all = append(all, t)
		if !searchStopWords[t] {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		kept = all
	}
	if len(kept) > maxSearchTerms {
		kept = kept[:maxSearchTerms]
	}
	return kept
}

// ftsTerm quotes one term for FTS5; longer terms also match as a prefix.
func ftsTerm(t string) string {
	q := `"` + t + `"`
	if len([]rune(t)) >= 4 {
		q += "*"
	}
	return q
}

func ftsJoin(terms []string, op string) string {
	parts := make([]string, 0, len(terms))
	for _, t := range terms {
		t = strings.ReplaceAll(t, `"`, "")
		if t == "" {
			continue
		}
		parts = append(parts, ftsTerm(t))
	}
	return strings.Join(parts, " "+op+" ")
}

// FTSMatchOR builds a safe MATCH expression where any term may match.
func FTSMatchOR(terms []string) string { return ftsJoin(terms, "OR") }

// FTSMatchAND builds a safe MATCH expression requiring every term.
func FTSMatchAND(terms []string) string { return ftsJoin(terms, "AND") }

// Stem is a deliberately crude English suffix stripper used only for
// Go-side matching (coverage, snippets, LIKE patterns). The FTS index uses
// the porter tokenizer.
func Stem(t string) string {
	for _, suf := range []string{"ing", "ed", "es", "ly", "s"} {
		if strings.HasSuffix(t, suf) && len([]rune(t))-len(suf) >= 3 {
			return strings.TrimSuffix(t, suf)
		}
	}
	return t
}

// foldRune maps common Latin accented letters to their base letter, one rune
// to one rune, so rune offsets stay valid.
func foldRune(r rune) rune {
	const from = "àáâãäåçèéêëìíîïñòóôõöùúûüýÿ"
	const to = "aaaaaaceeeeiiiinooooouuuuyy"
	fr, tr := []rune(from), []rune(to)
	for i, c := range fr {
		if c == r {
			return tr[i]
		}
	}
	return r
}

func fold(s string) string {
	return strings.Map(foldRune, strings.ToLower(s))
}

// TermMatches reports whether text contains term or its crude stem,
// ignoring case and common diacritics.
func TermMatches(text, term string) bool {
	text, term = fold(text), fold(term)
	return strings.Contains(text, term) || strings.Contains(text, Stem(term))
}

// MakeSnippet returns about max runes of text around the first matching term,
// with that match wrapped in [ ]. Cuts happen on rune boundaries and are
// marked with "...".
func MakeSnippet(text string, terms []string, max int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) == 0 {
		return ""
	}
	lower := []rune(fold(string(runes)))
	if len(lower) != len(runes) { // case folding changed the rune count
		lower = runes
	}
	hitStart, hitEnd := -1, -1
	for _, t := range terms {
		t = fold(t)
		for _, cand := range []string{t, Stem(t)} {
			c := []rune(cand)
			if len(c) == 0 {
				continue
			}
			if i := indexRunes(lower, c); i >= 0 && (hitStart < 0 || i < hitStart) {
				hitStart, hitEnd = i, i+len(c)
				for hitEnd < len(runes) && (unicode.IsLetter(runes[hitEnd]) || unicode.IsDigit(runes[hitEnd])) {
					hitEnd++
				}
			}
		}
	}
	start, end := 0, len(runes)
	if hitStart >= 0 {
		start = hitStart - max/3
		if start < 0 {
			start = 0
		}
	}
	if end-start > max {
		end = start + max
	}
	if hitStart >= 0 && hitEnd > end {
		end = hitEnd
	}
	var b strings.Builder
	if start > 0 {
		b.WriteString("...")
	}
	if hitStart >= 0 {
		b.WriteString(string(runes[start:hitStart]))
		b.WriteString("[" + string(runes[hitStart:hitEnd]) + "]")
		b.WriteString(string(runes[hitEnd:end]))
	} else {
		b.WriteString(string(runes[start:end]))
	}
	if end < len(runes) {
		b.WriteString("...")
	}
	return b.String()
}

func indexRunes(h, n []rune) int {
	for i := 0; i+len(n) <= len(h); i++ {
		ok := true
		for j := range n {
			if h[i+j] != n[j] {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return -1
}
