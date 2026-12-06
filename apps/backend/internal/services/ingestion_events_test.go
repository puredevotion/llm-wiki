package services

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/storage/memory"
)

func newIngestion(pub *memory.Store) *IngestionService {
	s := NewIngestionService(
		&mockActorRepo{actors: make(map[string]*domain.Actor)},
		&mockSourceRepo{sources: make(map[string]*domain.Source)},
		&mockZettelRepo{zettels: make(map[string]*domain.Zettel)},
		&mockTopicRepo{topics: make(map[string]*domain.Topic)},
		&mockGraphRepo{nodes: make(map[string]string)},
		&mockOpRepo{ops: make(map[string]*domain.Operation)},
		&mockVectorRepo{},
		&mockEmbeddingsClient{},
	)
	if pub != nil {
		s.WithEvents(pub.Events())
	}
	return s
}

var ingestPayload = domain.SummaryPayload{Project: "Alpha", Participants: []string{"Alice"}, Topics: []string{"Go"},
	Timestamp: time.Now(), Summary: "We decided.", Conclusions: []string{"Ship it"}}

func TestIngestEmitsKnowledgeIngestedForTheCaller(t *testing.T) {
	st := memory.NewStore()
	svc := newIngestion(st)
	ctx := WithCall(context.Background(), CallInfo{AgentID: "claude", RequestID: "req-9"})
	src, zet, err := svc.IngestSummary(ctx, ingestPayload)
	if err != nil {
		t.Fatal(err)
	}
	evs := eventsOf(t, st, domain.EventKnowledgeIngested)
	if len(evs) != 1 {
		t.Fatalf("want one event: %+v", evs)
	}
	e := evs[0]
	if e.ActorID != "claude" || e.RequestID != "req-9" || e.SubjectID != zet || e.SubjectKind != "zettel" ||
		e.PayloadString("source_id") != src || e.PayloadString("project_id") != "prj_Alpha" || len(e.PayloadStrings("topic_ids")) != 1 || e.PayloadString("title") == "" {
		t.Fatalf("event: %+v payload=%s", e, e.Payload)
	}
}

func TestIngestWithoutCallerOrPublisherEmitsNothing(t *testing.T) {
	st := memory.NewStore()
	if _, _, err := newIngestion(st).IngestSummary(context.Background(), ingestPayload); err != nil {
		t.Fatal(err)
	}
	if len(eventsOf(t, st, "")) != 0 {
		t.Fatal("no caller, no event")
	}
	ctx := WithCall(context.Background(), CallInfo{AgentID: "claude"})
	if _, _, err := newIngestion(nil).IngestSummary(ctx, ingestPayload); err != nil {
		t.Fatal(err)
	}
}

func TestIngestSurfacesEventPublishFailure(t *testing.T) {
	svc := newIngestion(nil)
	svc.WithEvents(failingPublisher{})
	ctx := WithCall(context.Background(), CallInfo{AgentID: "claude"})
	if _, _, err := svc.IngestSummary(ctx, ingestPayload); err == nil {
		t.Fatal("a lost event is an error the caller sees: the note exists but its provenance does not")
	}
}
