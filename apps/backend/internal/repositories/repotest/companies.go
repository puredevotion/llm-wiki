package repotest

import (
	"context"
	"errors"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

func newCompany(name string, at time.Time) *domain.Company {
	n := domain.NormalizeCompanyName(name)
	return &domain.Company{ID: domain.CompanyID(n), Name: name, NormalizedName: n, CreatedAt: at, UpdatedAt: at}
}

// CompanyContract exercises a company repository.
func CompanyContract(t *testing.T, repo repositories.CompanyRepository) {
	ctx := context.Background()
	if c, err := repo.FindByID(ctx, "missing"); err != nil || c != nil {
		t.Fatalf("missing by id: %v %v", c, err)
	}
	if c, err := repo.FindByNormalizedName(ctx, "missing"); err != nil || c != nil {
		t.Fatalf("missing by name: %v %v", c, err)
	}

	rabo := newCompany("Rabobank", base)
	rabo.Country, rabo.Website, rabo.Metadata = "NL", "https://rabobank.com", map[string]any{"k": "v"}
	got, outcome, err := repo.Upsert(ctx, rabo)
	if err != nil || outcome != repositories.UpsertCreated || got.ID != rabo.ID || got.Name != "Rabobank" {
		t.Fatalf("create: %+v %s %v", got, outcome, err)
	}
	stored, err := repo.FindByID(ctx, rabo.ID)
	if err != nil || stored == nil || stored.NormalizedName != "rabobank" || stored.Country != "NL" ||
		stored.Website != "https://rabobank.com" || stored.Metadata["k"] != "v" || stored.Aliases == nil ||
		!stored.CreatedAt.Equal(base) || !stored.UpdatedAt.Equal(base) || stored.ParentID != "" {
		t.Fatalf("roundtrip: %+v %v", stored, err)
	}

	// The same company spelled differently maps to one profile; empty fields
	// never clobber, the new spelling becomes an alias.
	later := base.Add(time.Hour)
	again := newCompany("Rabobank N.V.", later)
	again.Sector = "Banking"
	got, outcome, err = repo.Upsert(ctx, again)
	if err != nil || outcome != repositories.UpsertUpdated {
		t.Fatalf("merge: %s %v", outcome, err)
	}
	if got.ID != rabo.ID || got.Name != "Rabobank" || got.Country != "NL" || got.Sector != "Banking" ||
		len(got.Aliases) != 1 || got.Aliases[0] != "Rabobank N.V." || !got.UpdatedAt.Equal(later) || !got.CreatedAt.Equal(base) {
		t.Fatalf("merged: %+v", got)
	}
	byName, _ := repo.FindByNormalizedName(ctx, "rabobank")
	if byName == nil || byName.ID != rabo.ID || len(byName.Aliases) != 1 || byName.Sector != "Banking" {
		t.Fatalf("by normalised name: %+v", byName)
	}

	// Re-upserting what is stored changes nothing (and keeps updated_at).
	got, outcome, err = repo.Upsert(ctx, newCompany("rabobank n.v.", later.Add(time.Hour)))
	if err != nil || outcome != repositories.UpsertUnchanged || !got.UpdatedAt.Equal(later) {
		t.Fatalf("unchanged: %+v %s %v", got, outcome, err)
	}

	// Parent references must exist; empty parent is stored as NULL.
	vonovia := newCompany("Vonovia SE", base)
	if _, _, err := repo.Upsert(ctx, vonovia); err != nil {
		t.Fatal(err)
	}
	orphan := newCompany("Deutsche Wohnen", base)
	orphan.ParentID = "co_nope"
	if _, _, err := repo.Upsert(ctx, orphan); !errors.Is(err, domain.ErrInvalidReference) {
		t.Fatalf("unknown parent: %v", err)
	}
	if c, _ := repo.FindByNormalizedName(ctx, orphan.NormalizedName); c != nil {
		t.Fatal("rejected company must not be stored")
	}
	orphan.ParentID = vonovia.ID
	if _, outcome, err := repo.Upsert(ctx, orphan); err != nil || outcome != repositories.UpsertCreated {
		t.Fatalf("with parent: %s %v", outcome, err)
	}
	// Setting a parent later on an existing company is an update.
	buwog := newCompany("Buwog", base)
	if _, _, err := repo.Upsert(ctx, buwog); err != nil {
		t.Fatal(err)
	}
	link := newCompany("BUWOG AG", later)
	link.ParentID = vonovia.ID
	if got, outcome, err := repo.Upsert(ctx, link); err != nil || outcome != repositories.UpsertUpdated || got.ParentID != vonovia.ID {
		t.Fatalf("set parent: %+v %s %v", got, outcome, err)
	}
	bad := newCompany("Buwog", later)
	bad.ParentID = "co_nope"
	if _, _, err := repo.Upsert(ctx, bad); !errors.Is(err, domain.ErrInvalidReference) {
		t.Fatalf("unknown parent on update: %v", err)
	}

	names := func(f repositories.CompanyFilter) []string {
		t.Helper()
		list, err := repo.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range list {
			out = append(out, c.Name)
		}
		return out
	}
	eq := func(label string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: got %v want %v", label, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: got %v want %v", label, got, want)
			}
		}
	}
	eq("all by name", names(repositories.CompanyFilter{}), "Buwog", "Deutsche Wohnen", "Rabobank", "Vonovia SE")
	eq("limit", names(repositories.CompanyFilter{Limit: 2}), "Buwog", "Deutsche Wohnen")
	eq("query name", names(repositories.CompanyFilter{Query: "vonov"}), "Vonovia SE")
	eq("query case", names(repositories.CompanyFilter{Query: "RABO"}), "Rabobank")
	eq("query alias", names(repositories.CompanyFilter{Query: "N.V."}), "Rabobank")
	eq("query normalised", names(repositories.CompanyFilter{Query: "Deutsche Wohnen SE"}), "Deutsche Wohnen")
	eq("query none", names(repositories.CompanyFilter{Query: "zzz"}))
	eq("query like-escape", names(repositories.CompanyFilter{Query: "%"}))
	eq("subsidiaries", names(repositories.CompanyFilter{ParentID: vonovia.ID}), "Buwog", "Deutsche Wohnen")
}

// EventLinkContract exercises event links. companies and timeline share the
// backing store with links.
func EventLinkContract(t *testing.T, links repositories.EventLinkRepository, companies repositories.CompanyRepository,
	projects repositories.ProjectRepository, timeline repositories.TimelineRepository, actorID string) {
	ctx := context.Background()
	co := newCompany("Rabobank", base)
	if _, _, err := companies.Upsert(ctx, co); err != nil {
		t.Fatal(err)
	}
	if err := projects.Save(ctx, &domain.Project{ID: "proj_feed", Name: "CRE Weekly", Status: domain.ProjectActive, CreatedAt: base, UpdatedAt: base}); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"evt_a", "evt_b", "evt_c"} {
		at := base.Add(time.Duration(i) * 24 * time.Hour)
		if err := timeline.Save(ctx, &domain.Event{ID: id, Kind: domain.EventNews, Title: id, OccurredAt: &at, RecordedAt: base, Metadata: map[string]any{}}); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := links.CompanyEvents(ctx, co.ID, 0); err != nil || len(l) != 0 {
		t.Fatalf("no links yet: %v %v", l, err)
	}
	day := func(n int) time.Time { return base.Add(time.Duration(n) * 24 * time.Hour) }
	for _, l := range []domain.EventLink{
		{EventID: "evt_a", EntityID: co.ID, Role: "buyer", OccurredAt: day(0)},
		{EventID: "evt_c", EntityID: co.ID, Role: "", OccurredAt: day(2)},
		{EventID: "evt_b", EntityID: co.ID, Role: "seller", OccurredAt: day(1)},
	} {
		if err := links.LinkCompany(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	// Re-linking updates the role instead of duplicating.
	if err := links.LinkCompany(ctx, domain.EventLink{EventID: "evt_a", EntityID: co.ID, Role: "lender", OccurredAt: day(0)}); err != nil {
		t.Fatal(err)
	}
	got, err := links.CompanyEvents(ctx, co.ID, 0)
	if err != nil || len(got) != 3 || got[0].EventID != "evt_c" || got[1].EventID != "evt_b" || got[2].EventID != "evt_a" ||
		got[2].Role != "lender" || got[1].Role != "seller" || !got[0].OccurredAt.Equal(day(2)) || got[0].EntityID != co.ID {
		t.Fatalf("company events newest first: %+v %v", got, err)
	}
	if lim, _ := links.CompanyEvents(ctx, co.ID, 1); len(lim) != 1 || lim[0].EventID != "evt_c" {
		t.Fatalf("limit: %+v", lim)
	}
	for _, l := range []domain.EventLink{
		{EventID: "evt_a", EntityID: "proj_feed", OccurredAt: day(0)},
		{EventID: "evt_b", EntityID: "proj_feed", OccurredAt: day(1)},
		{EventID: "evt_b", EntityID: "proj_feed", OccurredAt: day(1)},
	} {
		if err := links.LinkProject(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := links.ProjectEvents(ctx, "proj_feed", 10); err != nil || len(p) != 2 || p[0].EventID != "evt_b" {
		t.Fatalf("project events: %+v %v", p, err)
	}
	// Unlinking removes one link only; unlinking a missing link is not an error.
	if err := links.UnlinkProject(ctx, "evt_a", "proj_feed"); err != nil {
		t.Fatal(err)
	}
	if err := links.UnlinkProject(ctx, "evt_a", "proj_feed"); err != nil {
		t.Fatalf("unlink twice: %v", err)
	}
	if p, _ := links.ProjectEvents(ctx, "proj_feed", 10); len(p) != 1 || p[0].EventID != "evt_b" {
		t.Fatalf("after unlink: %+v", p)
	}
	// Actor links mirror project links.
	for _, l := range []domain.EventLink{
		{EventID: "evt_a", EntityID: actorID, OccurredAt: day(0)},
		{EventID: "evt_c", EntityID: actorID, OccurredAt: day(2)},
		{EventID: "evt_c", EntityID: actorID, OccurredAt: day(2)},
	} {
		if err := links.LinkActor(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	if a, err := links.ActorEvents(ctx, actorID, 10); err != nil || len(a) != 2 || a[0].EventID != "evt_c" || a[1].EventID != "evt_a" {
		t.Fatalf("actor events newest first: %+v %v", a, err)
	}
	if a, _ := links.ActorEvents(ctx, actorID, 1); len(a) != 1 {
		t.Fatalf("actor limit: %+v", a)
	}
	if err := links.UnlinkActor(ctx, "evt_c", actorID); err != nil {
		t.Fatal(err)
	}
	if err := links.UnlinkActor(ctx, "evt_c", actorID); err != nil {
		t.Fatalf("unlink actor twice: %v", err)
	}
	if a, _ := links.ActorEvents(ctx, actorID, 10); len(a) != 1 || a[0].EventID != "evt_a" {
		t.Fatalf("after actor unlink: %+v", a)
	}
	if err := links.LinkActor(ctx, domain.EventLink{EventID: "evt_nope", EntityID: actorID, OccurredAt: base}); !errors.Is(err, domain.ErrInvalidReference) {
		t.Errorf("unknown event/actor: %v", err)
	}
	for name, err := range map[string]error{
		"unknown company":       links.LinkCompany(ctx, domain.EventLink{EventID: "evt_a", EntityID: "co_nope", OccurredAt: base}),
		"unknown event/company": links.LinkCompany(ctx, domain.EventLink{EventID: "evt_nope", EntityID: co.ID, OccurredAt: base}),
		"unknown project":       links.LinkProject(ctx, domain.EventLink{EventID: "evt_a", EntityID: "proj_nope", OccurredAt: base}),
		"unknown event/project": links.LinkProject(ctx, domain.EventLink{EventID: "evt_nope", EntityID: "proj_feed", OccurredAt: base}),
	} {
		if !errors.Is(err, domain.ErrInvalidReference) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
