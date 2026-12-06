package activity

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type fakeGraph struct {
	keys    map[string][]string
	related map[string][]domain.RelatedEntity
	err     error
	gotKeys []string
}

func (f *fakeGraph) ActionKeys(_ context.Context, id string, _ int) ([]string, error) {
	return f.keys[id], f.err
}

func (f *fakeGraph) Related(_ context.Context, keys []string) (map[string][]domain.RelatedEntity, error) {
	f.gotKeys = keys
	return f.related, f.err
}

var t0 = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

func seed(t *testing.T) *memory.Store {
	st := memory.NewStore()
	pub := func(e *domain.DomainEvent) {
		if err := st.Events().Publish(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	pub(&domain.DomainEvent{ID: "e1", Type: domain.EventAgentToolCalled, ActorID: "claude", SubjectID: "kb.search", SubjectKind: "tool", OccurredAt: t0, RequestID: "r1",
		Payload: json.RawMessage(`{"tool":"kb.search"}`)})
	pub(&domain.DomainEvent{ID: "e2", Type: domain.EventKnowledgeIngested, ActorID: "claude", SubjectID: "z1", SubjectKind: "zettel", OccurredAt: t0.Add(time.Minute), RequestID: "r2",
		Payload: json.RawMessage(`{"title":"Summary"}`)})
	pub(&domain.DomainEvent{ID: "e3", Type: domain.EventApprovalDecided, ActorID: "owner", SubjectID: "ap1", SubjectKind: "approval", OccurredAt: t0.Add(2 * time.Minute), RequestID: "r3",
		Payload: json.RawMessage(`{"decision":"approved","tool":"t"}`)})
	return st
}

func TestQueryJoinsGraphAndEvents(t *testing.T) {
	g := &fakeGraph{
		keys:    map[string][]string{"topic1": {"r2"}},
		related: map[string][]domain.RelatedEntity{"r2": {{Kind: "zettel", ID: "z1", Name: "Summary"}, {Kind: "topic", ID: "topic1", Name: "Go"}}},
	}
	q := New(seed(t).Events(), g)
	got, err := q.Query(context.Background(), domain.EventFilter{Entity: "topic1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "e2" {
		t.Fatalf("entity filter must follow the graph: %+v", got)
	}
	a := got[0]
	if a.ActorName != "claude" || len(a.Related) != 2 || a.Related[0].Name != "Summary" {
		t.Fatalf("name fallback and related: %+v", a)
	}
	if len(g.gotKeys) != 1 || g.gotKeys[0] != "r2" {
		t.Fatalf("related looked up by request key: %v", g.gotKeys)
	}
}

func TestQuerySubjectsBecomeRelatedAndNoEntitySkipsTheActionLookup(t *testing.T) {
	g := &fakeGraph{}
	q := New(seed(t).Events(), g)
	got, err := q.Query(context.Background(), domain.EventFilter{})
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	byID := map[string]*domain.Activity{}
	for _, a := range got {
		byID[a.ID] = a
	}
	if r := byID["e3"].Related; len(r) != 1 || r[0].Kind != "approval" || r[0].ID != "ap1" {
		t.Fatalf("approval subject: %+v", byID["e3"].Related)
	}
	if r := byID["e1"].Related; len(r) != 0 {
		t.Fatalf("tool subjects are not entities: %+v", r)
	}
	if r := byID["e2"].Related; len(r) != 1 || r[0].Kind != "zettel" || r[0].ID != "z1" {
		t.Fatalf("zettel subject when the graph has nothing: %+v", r)
	}
}

func TestQueryDoesNotDuplicateSubjectAlreadyRelated(t *testing.T) {
	g := &fakeGraph{related: map[string][]domain.RelatedEntity{"r2": {{Kind: "zettel", ID: "z1", Name: "Summary"}}}}
	got, _ := New(seed(t).Events(), g).Query(context.Background(), domain.EventFilter{ActorID: "claude"})
	for _, a := range got {
		if a.ID == "e2" && len(a.Related) != 1 {
			t.Fatalf("duplicate: %+v", a.Related)
		}
	}
}

func TestQueryPropagatesErrors(t *testing.T) {
	g := &fakeGraph{err: errors.New("graph down")}
	q := New(seed(t).Events(), g)
	if _, err := q.Query(context.Background(), domain.EventFilter{Entity: "x"}); err == nil {
		t.Fatal("action lookup error must surface")
	}
	if _, err := q.Query(context.Background(), domain.EventFilter{}); err == nil {
		t.Fatal("related lookup error must surface")
	}
}

func TestQueryEmptyResultIsNotNil(t *testing.T) {
	got, err := New(memory.NewStore().Events(), &fakeGraph{}).Query(context.Background(), domain.EventFilter{})
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
}
