package services

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

type fakeCreator struct {
	repo    *mockActorRepo
	created int
}

func (f *fakeCreator) CreateActor(_ context.Context, a *domain.Actor) error {
	f.created++
	f.repo.actors[a.ID] = a
	return nil
}

func newContactsUnderTest() (*ContactService, *mockActorRepo, *fakeCreator) {
	repo := &mockActorRepo{actors: map[string]*domain.Actor{}}
	cr := &fakeCreator{repo: repo}
	s := NewContactService(repo, cr, "+31638325884")
	s.now = func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) }
	return s, repo, cr
}

func TestObserveCreatesPersonOnceAcrossChannels(t *testing.T) {
	s, repo, cr := newContactsUnderTest()
	ctx := context.Background()
	if out := s.Observe(ctx, "whatsapp", "31612345678@s.whatsapp.net", ""); out != ContactCreated {
		t.Fatalf("whatsapp: %v", out)
	}
	a := repo.actors["actor_tel_31612345678"]
	if a == nil || a.Kind != "person" || a.DisplayName != "+31612345678" {
		t.Fatalf("actor: %+v", a)
	}
	if a.Metadata["number"] != "+31612345678" || a.Metadata["circle"] != "" || a.Metadata["first_seen"] == "" {
		t.Fatalf("metadata: %+v", a.Metadata)
	}
	// The same number on Signal is the same person; the push name replaces the bare number.
	if out := s.Observe(ctx, "signal", "+31612345678", "Sanne"); out != ContactUpdated {
		t.Fatalf("signal: %v", out)
	}
	if cr.created != 2 || len(repo.actors) != 1 {
		t.Fatalf("one person expected, created=%d actors=%d", cr.created, len(repo.actors))
	}
	a = repo.actors["actor_tel_31612345678"]
	if a.DisplayName != "Sanne" {
		t.Fatalf("name: %q", a.DisplayName)
	}
	srcs, _ := a.Metadata["sources"].([]string)
	if len(srcs) != 2 {
		t.Fatalf("sources: %#v", a.Metadata["sources"])
	}
	// Seen again with nothing new: no write.
	if out := s.Observe(ctx, "signal", "+31612345678", "Sanne"); out != ContactKnown || cr.created != 2 {
		t.Fatalf("again: %v created=%d", out, cr.created)
	}
}

func TestObserveNeverOverwritesAHumanSetName(t *testing.T) {
	s, repo, cr := newContactsUnderTest()
	repo.actors["actor_tel_31611111111"] = &domain.Actor{ID: "actor_tel_31611111111", Kind: "person", DisplayName: "Sanne de Vries",
		Metadata: map[string]any{"number": "+31611111111", "sources": []any{"whatsapp"}, "circle": ""}}
	if out := s.Observe(context.Background(), "whatsapp", "31611111111@s.whatsapp.net", "sanne"); out != ContactKnown || cr.created != 0 {
		t.Fatalf("%v created=%d", out, cr.created)
	}
	if repo.actors["actor_tel_31611111111"].DisplayName != "Sanne de Vries" {
		t.Fatal("name was overwritten")
	}
}

func TestObserveMatchesExistingPersonByNumber(t *testing.T) {
	s, repo, cr := newContactsUnderTest()
	repo.actors["actor_1796658844862526531"] = &domain.Actor{ID: "actor_1796658844862526531", Kind: "person", DisplayName: "Roos",
		Metadata: map[string]any{"number": "+31622222222"}}
	if out := s.Observe(context.Background(), "signal", "+31622222222", "Roos P"); out != ContactKnown || cr.created != 0 {
		t.Fatalf("%v created=%d", out, cr.created)
	}
}

func TestObserveSkips(t *testing.T) {
	s, _, cr := newContactsUnderTest()
	ctx := context.Background()
	for name, id := range map[string]string{
		"owner whatsapp": "31638325884@s.whatsapp.net",
		"owner signal":   "+31638325884",
		"owner device":   "31638325884:12@s.whatsapp.net",
		"group":          "120363000000000000@g.us",
		"status":         "status@broadcast",
		"lid":            "123456789012345@lid",
		"signal uuid":    "002de937-5b1e-4318-8308-3f06b91ff176",
		"empty":          "",
		"newsletter":     "120363@newsletter",
		"too short":      "123@s.whatsapp.net",
	} {
		if out := s.Observe(ctx, "whatsapp", id, "x"); out != ContactSkipped {
			t.Errorf("%s: %v", name, out)
		}
	}
	if cr.created != 0 {
		t.Fatalf("created %d", cr.created)
	}
	if st := s.Stats(); st.Skipped != 10 || st.Unresolvable < 2 {
		t.Fatalf("stats: %+v", st)
	}
}

func TestObserveDeviceSuffixIsStripped(t *testing.T) {
	s, repo, _ := newContactsUnderTest()
	s.Observe(context.Background(), "whatsapp", "31699999999:7@s.whatsapp.net", "")
	if repo.actors["actor_tel_31699999999"] == nil {
		t.Fatalf("actors: %v", repo.actors)
	}
}
