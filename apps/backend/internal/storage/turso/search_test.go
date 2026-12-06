package turso

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

const migrationsDir = "../../../migrations"

func migratedStore(t *testing.T) *Store {
	t.Helper()
	s := newEmptyStore(t)
	if err := s.MigrateDir(context.Background(), migrationsDir); err != nil {
		t.Fatal(err)
	}
	return s
}

func saveZettel(t *testing.T, s *Store, id, title, body string) {
	t.Helper()
	now := time.Now().Truncate(time.Second)
	if err := s.Zettels().Save(context.Background(), &domain.Zettel{ID: id, Title: title, Body: body, Lifecycle: "evergreen", Status: "active", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
}

func searchIDs(t *testing.T, s *Store, q domain.SearchQuery) []*domain.SearchResult {
	t.Helper()
	res, err := s.SearchIndex().SearchAll(context.Background(), q)
	if err != nil {
		t.Fatalf("search %q: %v", q.Text, err)
	}
	return res
}

// Upgrade: zettels written under the old (unstemmed) FTS index must be
// searchable with stemming after migration 000008, and triggers must keep
// working for new writes, updates and deletes.
func TestFTSMigrationUpgradeKeepsDataAndAddsStemming(t *testing.T) {
	ctx := context.Background()
	s := newEmptyStore(t)

	// Production state: migrations 000001-000007 applied.
	old := t.TempDir()
	entries, err := filepath.Glob(filepath.Join(migrationsDir, "00000[1-7]_*.sql"))
	if err != nil || len(entries) != 7 {
		t.Fatalf("expected 7 old migrations, got %d (%v)", len(entries), err)
	}
	for _, f := range entries {
		b, _ := os.ReadFile(f)
		if err := os.WriteFile(filepath.Join(old, filepath.Base(f)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MigrateDir(ctx, old); err != nil {
		t.Fatal(err)
	}
	saveZettel(t, s, "z1", "Release notes", "We deployed the service on Friday")
	saveZettel(t, s, "z2", "Cafe", "Met at the café downtown")

	// Old index: no stemming, so "deploying" does not find "deployed".
	repo := s.Zettels()
	if got, _ := repo.SearchZettels(ctx, `"deploying"`, 5); len(got) != 0 {
		t.Fatalf("precondition: old index should not stem, got %d", len(got))
	}

	if err := s.MigrateDir(ctx, migrationsDir); err != nil {
		t.Fatalf("upgrade migration: %v", err)
	}

	for _, c := range []struct{ q, id string }{{"deploying", "z1"}, {"deployed", "z1"}, {"cafe", "z2"}, {"café", "z2"}} {
		res := searchIDs(t, s, domain.SearchQuery{Text: c.q, Limit: 5, Kinds: []string{"zettel"}})
		if len(res) != 1 || res[0].ID != c.id {
			t.Errorf("query %q: got %+v, want %s", c.q, res, c.id)
		}
	}

	// Triggers still sync.
	saveZettel(t, s, "z3", "Fresh", "Brand new migrations were running")
	if res := searchIDs(t, s, domain.SearchQuery{Text: "migrating", Limit: 5}); len(res) == 0 || res[0].ID != "z3" {
		t.Errorf("insert trigger: %+v", res)
	}
	saveZettel(t, s, "z3", "Fresh", "Totally different words about kayaks")
	if res := searchIDs(t, s, domain.SearchQuery{Text: "migrating", Limit: 5}); len(res) != 0 {
		t.Errorf("update trigger left stale index rows: %+v", res)
	}
	if res := searchIDs(t, s, domain.SearchQuery{Text: "kayak", Limit: 5}); len(res) != 1 {
		t.Errorf("update trigger missing new text: %+v", res)
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM zettels WHERE id = 'z3'"); err != nil {
		t.Fatal(err)
	}
	if res := searchIDs(t, s, domain.SearchQuery{Text: "kayak", Limit: 5}); len(res) != 0 {
		t.Errorf("delete trigger: %+v", res)
	}

	// Idempotent re-run.
	if err := s.MigrateDir(ctx, migrationsDir); err != nil {
		t.Fatal(err)
	}
}

func TestSearchIndexNeverFailsOnSyntaxCharacters(t *testing.T) {
	s := migratedStore(t)
	saveZettel(t, s, "z1", "Zero downtime deploys", "Use blue-green with a health check")
	for _, q := range []string{
		`"`, `""`, `"unterminated`, `foo AND`, `OR`, `NOT`, `NEAR(a b)`, `title:foo`, `body: bar*`, `(`, `)`, `a - b`,
		`-deploys`, `deploys*`, `^deploys`, `zero-downtime`, `'; DROP TABLE zettels; --`, `*`, `NEAR/2`, `{title}: x`, `+ - * / \ ?`,
	} {
		if _, err := s.SearchIndex().SearchAll(context.Background(), domain.SearchQuery{Text: q, Limit: 5}); err != nil {
			t.Errorf("query %q failed: %v", q, err)
		}
	}
	res := searchIDs(t, s, domain.SearchQuery{Text: `"zero-downtime" deploys*`, Limit: 5})
	if len(res) != 1 || res[0].ID != "z1" {
		t.Errorf("hyphenated phrase: %+v", res)
	}
	if got := searchIDs(t, s, domain.SearchQuery{Text: "nomatchatall", Limit: 5}); got == nil {
		t.Error("no hits must be an empty slice, not nil (JSON [] not null)")
	}
	if got := searchIDs(t, s, domain.SearchQuery{Text: `"`, Limit: 5}); len(got) != 0 {
		t.Errorf("punctuation only should return nothing: %+v", got)
	}
}

func TestZettelRepoSearchIsSyntaxSafe(t *testing.T) {
	s := migratedStore(t)
	saveZettel(t, s, "z1", "Zero downtime", "blue-green deploys")
	for _, q := range []string{`"`, `foo AND`, `title:x`, `NEAR(`, `zero-downtime`} {
		if _, err := s.Zettels().SearchZettels(context.Background(), q, 5); err != nil {
			t.Errorf("%q: %v", q, err)
		}
	}
	got, _ := s.Zettels().SearchZettels(context.Background(), `"deploying" zero-downtime`, 5)
	if len(got) != 1 {
		t.Errorf("expected stemmed hit, got %d", len(got))
	}
}

func TestSearchRecallAndRanking(t *testing.T) {
	s := migratedStore(t)
	saveZettel(t, s, "both", "Database migration plan", "We decided to migrate the database to Postgres in March")
	saveZettel(t, s, "one", "Lunch", "Someone asked about the database at lunch")
	saveZettel(t, s, "none", "Gardening", "Tomatoes need sun")

	// A natural-language question must still match (OR + stop words dropped),
	// and the doc matching more terms ranks first.
	res := searchIDs(t, s, domain.SearchQuery{Text: "How did we decide to migrate the database?", Limit: 10})
	if len(res) != 2 || res[0].ID != "both" || res[1].ID != "one" {
		t.Fatalf("ranking: %+v", res)
	}
	if res[0].Score <= res[1].Score || res[0].Score > 1 || res[1].Score <= 0 {
		t.Errorf("scores should descend within (0,1]: %v %v", res[0].Score, res[1].Score)
	}
	if res[0].Kind != "zettel" || res[0].Lifecycle != "evergreen" || res[0].Snippet == "" {
		t.Errorf("fields: %+v", res[0])
	}
	// Prefix matching on longer terms.
	if res := searchIDs(t, s, domain.SearchQuery{Text: "postgr", Limit: 5}); len(res) != 1 || res[0].ID != "both" {
		t.Errorf("prefix: %+v", res)
	}
	// Title hits outrank body-only hits.
	saveZettel(t, s, "title", "Kayak", "paddle")
	saveZettel(t, s, "body", "Boats", "a kayak is a boat")
	res = searchIDs(t, s, domain.SearchQuery{Text: "kayak", Limit: 5})
	if len(res) != 2 || res[0].ID != "title" {
		t.Errorf("title weighting: %+v", res)
	}
	// Limit respected.
	if res := searchIDs(t, s, domain.SearchQuery{Text: "kayak", Limit: 1}); len(res) != 1 {
		t.Errorf("limit: %+v", res)
	}
}

func TestSearchIndexOtherKinds(t *testing.T) {
	s := migratedStore(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	if err := s.Topics().Save(ctx, &domain.Topic{ID: "t1", Name: "Kubernetes deployments", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.Sources().Save(ctx, &domain.Source{ID: "s1", Kind: "url", URI: "https://example.com/k8s", Title: "Kubernetes deployment guide", ContentHash: "h", CapturedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.Timeline().Save(ctx, &domain.Event{ID: "e1", Kind: "meeting", Title: "Deploy review", Body: "We reviewed the kubernetes rollout 100% done_ok", RecordedAt: now}); err != nil {
		t.Fatal(err)
	}
	saveZettel(t, s, "z1", "Cluster notes", "kubernetes is our deployment target")

	res := searchIDs(t, s, domain.SearchQuery{Text: "kubernetes deploying", Limit: 10})
	kinds := map[string]string{}
	for _, r := range res {
		kinds[r.Kind] = r.ID
		if r.Score <= 0 || r.Score > 1 || r.Title == "" {
			t.Errorf("bad hit %+v", r)
		}
	}
	for k, id := range map[string]string{"zettel": "z1", "topic": "t1", "source": "s1", "event": "e1"} {
		if kinds[k] != id {
			t.Errorf("kind %s: got %q want %q (all: %+v)", k, kinds[k], id, res)
		}
	}
	for i := 1; i < len(res); i++ {
		if res[i].Score > res[i-1].Score {
			t.Errorf("not sorted by score: %+v", res)
		}
	}

	only := searchIDs(t, s, domain.SearchQuery{Text: "kubernetes", Limit: 10, Kinds: []string{"topic", "event"}})
	for _, r := range only {
		if r.Kind != "topic" && r.Kind != "event" {
			t.Errorf("kind filter leaked %+v", r)
		}
	}
	if len(only) != 2 {
		t.Errorf("expected topic+event, got %+v", only)
	}
	// LIKE wildcards in user text are literal.
	if got := searchIDs(t, s, domain.SearchQuery{Text: "100% done_ok", Limit: 10, Kinds: []string{"event"}}); len(got) != 1 {
		t.Errorf("wildcard text: %+v", got)
	}
	if got := searchIDs(t, s, domain.SearchQuery{Text: "%", Limit: 10, Kinds: []string{"event", "topic", "source"}}); len(got) != 0 {
		t.Errorf("bare wildcard must not match everything: %+v", got)
	}
}

func TestSearchIndexSurfacesDatabaseErrors(t *testing.T) {
	s := migratedStore(t)
	s.Close()
	for _, kinds := range [][]string{{"zettel"}, {"topic"}, {"source"}, {"event"}} {
		if _, err := s.SearchIndex().SearchAll(context.Background(), domain.SearchQuery{Text: "x", Limit: 5, Kinds: kinds}); err == nil {
			t.Errorf("%v: expected error on closed db", kinds)
		}
	}
}
