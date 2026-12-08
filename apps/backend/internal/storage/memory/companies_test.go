package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func TestCompanyContract(t *testing.T) { repotest.CompanyContract(t, NewStore().Companies()) }

func TestEventLinkContract(t *testing.T) {
	s := NewStore()
	repotest.EventLinkContract(t, s.EventLinks(), s.Companies(), s.Projects(), s.Timeline(), "act_ann")
}

func TestTimelineStore(t *testing.T) {
	s := NewStore()
	ctx := context.Background()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, id := range []string{"a", "b", "c"} {
		at := t0.Add(time.Duration(i) * time.Hour)
		if err := s.Timeline().Save(ctx, &domain.Event{ID: id, Kind: domain.EventNews, Title: id, OccurredAt: &at, Metadata: map[string]any{"i": i}}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Timeline().FindByID(ctx, "b")
	if err != nil || got == nil || got.Title != "b" || got.Metadata["i"] != 1 {
		t.Fatalf("find: %+v %v", got, err)
	}
	got.Metadata["i"] = 99
	if again, _ := s.Timeline().FindByID(ctx, "b"); again.Metadata["i"] != 1 {
		t.Fatal("returned events must be copies")
	}
	if none, _ := s.Timeline().FindByID(ctx, "zzz"); none != nil {
		t.Fatal("missing event")
	}
	from := t0.Add(30 * time.Minute)
	list, err := s.Timeline().Fetch(ctx, &from, nil, 10)
	if err != nil || len(list) != 2 || list[0].ID != "c" {
		t.Fatalf("fetch newest first from: %+v %v", list, err)
	}
	to := t0.Add(90 * time.Minute)
	if list, _ := s.Timeline().Fetch(ctx, nil, &to, 1); len(list) != 1 || list[0].ID != "b" {
		t.Fatalf("fetch to + limit: %+v", list)
	}
}

func TestCompanyTxRollback(t *testing.T) {
	s := NewStore()
	ctx := context.Background()
	boom := errors.New("boom")
	n := domain.NormalizeCompanyName("Rabobank")
	err := s.WithTx(ctx, func(ctx context.Context) error {
		if _, _, err := s.Companies().Upsert(ctx, &domain.Company{ID: domain.CompanyID(n), Name: "Rabobank", NormalizedName: n}); err != nil {
			return err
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
