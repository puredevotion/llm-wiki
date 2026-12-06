package services

import "testing"

func TestOverlapsAndCovers(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"kb.*", "kb.*", true},
		{"kb.*", "kb.search:read", true},
		{"kb.search:read", "kb.*", true},
		{"kb.*", "gmail.*", false},
		{"kb.search:*", "kb.*", true},
		{"*", "gmail.send", true},
		{"kb.search:read", "kb.ingest:write", false},
		{"gmail.send", "kb.*", false},
	} {
		if got := overlaps(c.a, c.b); got != c.want {
			t.Errorf("overlaps(%q, %q) = %v", c.a, c.b, got)
		}
	}
	if literalPrefix("kb.search") != "kb.search" || literalPrefix("kb.*x") != "kb." {
		t.Error("literalPrefix")
	}
	for _, c := range []struct {
		outer, inner string
		want         bool
	}{
		{"kb.*", "kb.search:*", true},
		{"*", "kb.*", true},
		{"kb.*", "gmail.*", false},
		{"kb.?*", "kb.x*", false},
		{"kb.*", "kb.[a]", false},
	} {
		if got := covers(c.outer, c.inner); got != c.want {
			t.Errorf("covers(%q, %q) = %v", c.outer, c.inner, got)
		}
	}
}
