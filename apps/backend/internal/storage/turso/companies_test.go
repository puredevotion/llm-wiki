package turso

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func TestCompanyContract(t *testing.T) { repotest.CompanyContract(t, setupAgentDB(t).Companies()) }

func TestEventLinkContract(t *testing.T) {
	s := setupAgentDB(t)
	if err := s.Actors().Save(context.Background(), &domain.Actor{ID: "act_ann", Kind: "person", DisplayName: "Ann", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	repotest.EventLinkContract(t, s.EventLinks(), s.Companies(), s.Projects(), s.Timeline(), "act_ann")
	err := s.EventLinks().LinkActor(context.Background(), domain.EventLink{EventID: "evt_a", EntityID: "act_nope", OccurredAt: time.Now()})
	if !errors.Is(err, domain.ErrInvalidReference) {
		t.Fatalf("unknown actor: %v", err)
	}
}

func TestCompanySchemaConstraints(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	ins := "INSERT INTO companies (id, name, normalized_name, created_at, updated_at) VALUES (?, ?, ?, 'x', 'x')"
	if _, err := s.db.ExecContext(ctx, ins, "c1", "A", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, ins, "c2", "A NV", "a"); err == nil {
		t.Error("normalized_name must be unique")
	}
	var parent any
	if err := s.db.QueryRowContext(ctx, "SELECT parent_id FROM companies WHERE id = 'c1'").Scan(&parent); err != nil || parent != nil {
		t.Errorf("parent defaults to NULL: %v %v", parent, err)
	}
}

func TestCompanyUpsertStoresEmptyParentAsNull(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	n := domain.NormalizeCompanyName("Rabobank")
	if _, _, err := s.Companies().Upsert(ctx, &domain.Company{ID: domain.CompanyID(n), Name: "Rabobank", NormalizedName: n}); err != nil {
		t.Fatal(err)
	}
	var parent any
	if err := s.db.QueryRowContext(ctx, "SELECT parent_id FROM companies").Scan(&parent); err != nil || parent != nil {
		t.Fatalf("empty parent must be NULL: %v %v", parent, err)
	}
}

func TestCompanyUpsertJoinsTransaction(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	boom := errors.New("boom")
	n := domain.NormalizeCompanyName("Rabobank")
	err := s.WithTx(ctx, func(ctx context.Context) error {
		if _, _, err := s.Companies().Upsert(ctx, &domain.Company{ID: domain.CompanyID(n), Name: "Rabobank", NormalizedName: n}); err != nil {
			return err
		}
		if c, err := s.Companies().FindByNormalizedName(ctx, n); err != nil || c == nil {
			return errors.New("must see own write inside the transaction")
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if c, _ := s.Companies().FindByNormalizedName(ctx, n); c != nil {
		t.Fatal("rolled back company must be gone")
	}
}

func TestCompanyStoreErrorsSurface(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	s.db.Close()
	c := &domain.Company{ID: "co_x", Name: "X", NormalizedName: "x"}
	if _, _, err := s.Companies().Upsert(ctx, c); err == nil {
		t.Error("upsert on closed db")
	}
	if _, err := s.Companies().FindByID(ctx, "x"); err == nil {
		t.Error("find on closed db")
	}
	if _, err := s.Companies().List(ctx, repositories.CompanyFilter{}); err == nil {
		t.Error("list on closed db")
	}
	l := domain.EventLink{EventID: "e", EntityID: "c"}
	if err := s.EventLinks().LinkCompany(ctx, l); err == nil {
		t.Error("link on closed db")
	}
	if err := s.EventLinks().LinkProject(ctx, l); err == nil {
		t.Error("link project on closed db")
	}
	if _, err := s.EventLinks().CompanyEvents(ctx, "c", 1); err == nil {
		t.Error("company events on closed db")
	}
}

func TestSearchIndexFindsCompanies(t *testing.T) {
	s := migratedStore(t)
	ctx := context.Background()
	n := domain.NormalizeCompanyName("Vonovia SE")
	if _, _, err := s.Companies().Upsert(ctx, &domain.Company{ID: domain.CompanyID(n), Name: "Vonovia SE", NormalizedName: n,
		Description: "German residential landlord", Aliases: []string{"Vonovia Group"}}); err != nil {
		t.Fatal(err)
	}
	res := searchIDs(t, s, domain.SearchQuery{Text: "vonovia"})
	if len(res) != 1 || res[0].Kind != domain.SearchKindCompany || res[0].ID != domain.CompanyID(n) || res[0].Title != "Vonovia SE" {
		t.Fatalf("company hit: %+v", res)
	}
	if res := searchIDs(t, s, domain.SearchQuery{Text: "residential landlord", Kinds: []string{domain.SearchKindCompany}}); len(res) != 1 {
		t.Fatalf("description hit: %+v", res)
	}
	if res := searchIDs(t, s, domain.SearchQuery{Text: "vonovia", Kinds: []string{domain.SearchKindEvent}}); len(res) != 0 {
		t.Fatalf("kinds filter: %+v", res)
	}
}

// A database created by the previous release (migrations up to 000008) with
// timeline events keeps them when 000009 runs, accepts kind "news" and can
// link events to companies and projects.
func TestMigration0009UpgradesDatabaseWithExistingEvents(t *testing.T) {
	ctx := context.Background()
	all, err := filepath.Glob("../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	old := t.TempDir()
	for _, f := range all {
		if migrationVersion(f) >= "000009" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(old, filepath.Base(f)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := newEmptyStore(t)
	if err := s.MigrateDir(ctx, old); err != nil {
		t.Fatal(err)
	}
	if hasTable(t, s, "companies") {
		t.Fatal("old schema must not have companies yet")
	}
	at := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	if err := s.Timeline().Save(ctx, &domain.Event{ID: "evt_old", Kind: domain.EventMeeting, Title: "Old meeting", Body: "kept", OccurredAt: &at, RecordedAt: at, Metadata: map[string]any{"x": "y"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Projects().Save(ctx, &domain.Project{ID: "p1", Name: "CRE Weekly", Status: domain.ProjectActive, CreatedAt: at, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}

	if err := s.MigrateDir(ctx, "../../../migrations"); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if v := appliedVersions(t, s); v[len(v)-1] < "000009" {
		t.Fatalf("versions: %v", v)
	}
	old1, err := s.Timeline().FindByID(ctx, "evt_old")
	if err != nil || old1 == nil || old1.Title != "Old meeting" || old1.Body != "kept" || old1.Metadata["x"] != "y" || old1.Kind != domain.EventMeeting {
		t.Fatalf("old event must survive: %+v %v", old1, err)
	}
	if err := s.Timeline().Save(ctx, &domain.Event{ID: "evt_news", Kind: domain.EventNews, Title: "Deal", OccurredAt: &at, RecordedAt: at}); err != nil {
		t.Fatalf("news kind: %v", err)
	}
	n := domain.NormalizeCompanyName("Rabobank")
	co, _, err := s.Companies().Upsert(ctx, &domain.Company{ID: domain.CompanyID(n), Name: "Rabobank", NormalizedName: n, CreatedAt: at, UpdatedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EventLinks().LinkCompany(ctx, domain.EventLink{EventID: "evt_news", EntityID: co.ID, Role: "buyer", OccurredAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := s.EventLinks().LinkProject(ctx, domain.EventLink{EventID: "evt_news", EntityID: "p1", OccurredAt: at}); err != nil {
		t.Fatal(err)
	}
	// Search still works on the rebuilt schema (FTS untouched).
	if _, err := s.SearchIndex().SearchAll(ctx, domain.SearchQuery{Text: "meeting rabobank"}); err != nil {
		t.Fatalf("search after upgrade: %v", err)
	}
	var idx int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_events_time'").Scan(&idx); err != nil || idx != 1 {
		t.Fatalf("events index kept: %d %v", idx, err)
	}
	if !strings.HasPrefix(co.ID, "co_") {
		t.Fatal(co.ID)
	}
}
