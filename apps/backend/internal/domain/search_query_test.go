package domain

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseSearchTerms(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"plain", "deploy pipeline", []string{"deploy", "pipeline"}},
		{"natural question drops stop words", "How did we decide on the database?", []string{"decide", "database"}},
		{"quotes and hyphens split", `"zero-downtime" deploy`, []string{"zero", "downtime", "deploy"}},
		{"colon and parens", "title:foo (bar)", []string{"title", "foo", "bar"}},
		{"operator words are plain words", "cats AND dogs OR birds NOT fish NEAR water", []string{"cats", "dogs", "birds", "fish", "near", "water"}},
		{"trailing star", "deploy*", []string{"deploy"}},
		{"only stop words falls back to tokens", "the who", []string{"the", "who"}},
		{"only punctuation", `"*-:() `, nil},
		{"dedupe and lowercase", "Go go GO", []string{"go"}},
		{"unicode kept", "Café résumé", []string{"café", "résumé"}},
		{"dutch stop words", "wat is het besluit over de database", []string{"besluit", "database"}},
		{"cap", "a1 b2 c3 d4 e5 f6 g7 h8 i9 j10 k11 l12 m13 n14", []string{"a1", "b2", "c3", "d4", "e5", "f6", "g7", "h8", "i9", "j10", "k11", "l12"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ParseSearchTerms(c.in)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("ParseSearchTerms(%q) = %#v, want %#v", c.in, got, c.want)
			}
		})
	}
}

func TestFTSMatchExpression(t *testing.T) {
	cases := []struct {
		name  string
		terms []string
		want  string
	}{
		{"empty", nil, ""},
		{"short exact long prefix", []string{"go", "deploy"}, `"go" OR "deploy"*`},
		{"single", []string{"database"}, `"database"*`},
		{"embedded quote is stripped", []string{`a"b`}, `"ab"`},
		{"only quote dropped", []string{`"`}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := FTSMatchOR(c.terms); got != c.want {
				t.Fatalf("got %q want %q", got, c.want)
			}
		})
	}
	if got := FTSMatchAND([]string{"go", "deploy"}); got != `"go" AND "deploy"*` {
		t.Fatalf("and: %q", got)
	}
}

func TestStemAndMatch(t *testing.T) {
	if Stem("deploying") != Stem("deployed") {
		t.Fatal("deploying and deployed must share a stem")
	}
	if Stem("go") != "go" {
		t.Fatal("short words are untouched")
	}
	if !TermMatches("we deployed it", "deploying") {
		t.Fatal("stem match expected")
	}
	if TermMatches("nothing here", "deploying") {
		t.Fatal("no match expected")
	}
}

func TestSearchQueryWantsKind(t *testing.T) {
	if !(SearchQuery{}).WantsKind(SearchKindEvent) {
		t.Fatal("empty kinds means all")
	}
	q := SearchQuery{Kinds: []string{SearchKindTopic}}
	if !q.WantsKind(SearchKindTopic) || q.WantsKind(SearchKindZettel) {
		t.Fatal("kind filter")
	}
}

func TestMakeSnippet(t *testing.T) {
	body := strings.Repeat("filler word ", 40) + "the deployment pipeline broke" + strings.Repeat(" tail", 60)
	s := MakeSnippet(body, []string{"pipeline"}, 100)
	if !strings.Contains(s, "[pipeline]") {
		t.Fatalf("highlight missing: %q", s)
	}
	if !strings.HasPrefix(s, "...") || !strings.HasSuffix(s, "...") {
		t.Fatalf("expected ellipses on both sides: %q", s)
	}
	if n := len([]rune(s)); n > 115 {
		t.Fatalf("too long: %d", n)
	}
	s = MakeSnippet(strings.Repeat("é", 300), []string{"zzz"}, 50)
	if !strings.HasSuffix(s, "...") || strings.ContainsRune(s, '�') {
		t.Fatalf("bad truncation: %q", s)
	}
	if got := MakeSnippet("short body", nil, 100); got != "short body" {
		t.Fatalf("short: %q", got)
	}
	if got := MakeSnippet("", []string{"a"}, 100); got != "" {
		t.Fatalf("empty: %q", got)
	}
	if got := MakeSnippet("Met at the Café", []string{"cafe"}, 100); got != "Met at the [Café]" {
		t.Fatalf("diacritic highlight: %q", got)
	}
	if got := MakeSnippet("we deployed it", []string{"deploying"}, 100); got != "we [deployed] it" {
		t.Fatalf("stem highlight: %q", got)
	}
}
