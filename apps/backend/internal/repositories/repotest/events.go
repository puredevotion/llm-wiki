package repotest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// EventOutboxContract checks outbox behaviour shared by every adapter.
func EventOutboxContract(t *testing.T, repo repositories.EventOutbox) {
	ctx := context.Background()
	mk := func(id, typ, actor, subject string, at time.Time, req string) *domain.DomainEvent {
		return &domain.DomainEvent{ID: id, Type: typ, ActorID: actor, SubjectID: subject, SubjectKind: "zettel", OccurredAt: at, RequestID: req,
			Payload: json.RawMessage(`{"tool":"kb.search"}`)}
	}
	for _, e := range []*domain.DomainEvent{
		mk("e1", domain.EventAgentToolCalled, "a1", "z1", base, "r1"),
		mk("e2", domain.EventAgentToolCalled, "a2", "z2", base.Add(time.Minute), "r2"),
		mk("e3", domain.EventKnowledgeIngested, "a1", "z3", base.Add(2*time.Minute), "r3"),
	} {
		if err := repo.Publish(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.Publish(ctx, mk("e1", domain.EventAgentToolCalled, "a1", "z1", base, "r1")); err == nil {
		t.Fatal("duplicate event id must fail")
	}
	pending, err := repo.Pending(ctx, 10, 3)
	if err != nil || len(pending) != 3 || pending[0].ID != "e1" || pending[2].ID != "e3" {
		t.Fatalf("pending oldest first: %+v %v", pending, err)
	}
	if string(pending[0].Payload) != `{"tool":"kb.search"}` || !pending[0].OccurredAt.Equal(base) || pending[0].RequestID != "r1" || pending[0].SubjectKind != "zettel" {
		t.Fatalf("fields roundtrip: %+v", pending[0])
	}
	if lim, _ := repo.Pending(ctx, 2, 3); len(lim) != 2 {
		t.Fatal("pending limit")
	}
	if err := repo.MarkPublished(ctx, "e1", base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if pending, _ = repo.Pending(ctx, 10, 3); len(pending) != 2 || pending[0].ID != "e2" {
		t.Fatalf("published events leave the queue: %+v", pending)
	}
	row, _ := repo.Get(ctx, "e1")
	if row == nil || row.PublishedAt == nil || !row.PublishedAt.Equal(base.Add(time.Hour)) {
		t.Fatalf("published_at: %+v", row)
	}
	if row, err := repo.Get(ctx, "nope"); err != nil || row != nil {
		t.Fatalf("unknown id: %+v %v", row, err)
	}
	for i := 0; i < 3; i++ {
		if err := repo.MarkFailed(ctx, "e2", "boom"); err != nil {
			t.Fatal(err)
		}
	}
	row, _ = repo.Get(ctx, "e2")
	if row.Attempts != 3 || row.LastError != "boom" || row.PublishedAt != nil {
		t.Fatalf("failure bookkeeping: %+v", row)
	}
	if pending, _ = repo.Pending(ctx, 10, 3); len(pending) != 1 || pending[0].ID != "e3" {
		t.Fatalf("events at max attempts leave the queue: %+v", pending)
	}

	all, err := repo.Query(ctx, domain.EventFilter{})
	if err != nil || len(all) != 3 || all[0].ID != "e3" || all[2].ID != "e1" {
		t.Fatalf("query newest first: %+v %v", all, err)
	}
	if all[2].Summary == "" || all[2].ActorID != "a1" || all[2].SubjectID != "z1" || all[2].RequestID != "r1" || !all[2].OccurredAt.Equal(base) {
		t.Fatalf("query fields: %+v", all[2])
	}
	if got, _ := repo.Query(ctx, domain.EventFilter{ActorID: "a1"}); len(got) != 2 {
		t.Fatalf("actor filter: %+v", got)
	}
	from, to := base.Add(30*time.Second), base.Add(90*time.Second)
	if got, _ := repo.Query(ctx, domain.EventFilter{From: &from, To: &to}); len(got) != 1 || got[0].ID != "e2" {
		t.Fatalf("time range: %+v", got)
	}
	if got, _ := repo.Query(ctx, domain.EventFilter{Entity: "z3"}); len(got) != 1 || got[0].ID != "e3" {
		t.Fatalf("entity as subject: %+v", got)
	}
	if got, _ := repo.Query(ctx, domain.EventFilter{Entity: "a2"}); len(got) != 1 || got[0].ID != "e2" {
		t.Fatalf("entity as actor: %+v", got)
	}
	if got, _ := repo.Query(ctx, domain.EventFilter{Entity: "other", ActionKeys: []string{"r1", "e3"}}); len(got) != 2 {
		t.Fatalf("entity via action keys (request id or event id): %+v", got)
	}
	if got, _ := repo.Query(ctx, domain.EventFilter{Limit: 1}); len(got) != 1 {
		t.Fatalf("limit: %+v", got)
	}
}

// AtomicityContract checks that audit rows and their events commit or roll
// back together.
func AtomicityContract(t *testing.T, tx repositories.Transactor, audit repositories.AuditRepository, outbox repositories.EventOutbox) {
	ctx := context.Background()
	ev := func(id string) *domain.DomainEvent {
		return &domain.DomainEvent{ID: id, Type: domain.EventAgentToolCalled, ActorID: "a1", OccurredAt: base}
	}
	err := tx.WithTx(ctx, func(ctx context.Context) error {
		if err := audit.Append(ctx, &domain.AuditEntry{ID: "t1", AgentID: "a1", CreatedAt: base}); err != nil {
			return err
		}
		return outbox.Publish(ctx, ev("t1"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := audit.List(ctx, "", 10); len(l) != 1 {
		t.Fatalf("committed audit row missing: %+v", l)
	}
	if r, _ := outbox.Get(ctx, "t1"); r == nil {
		t.Fatal("committed event missing")
	}
	boom := errors.New("boom")
	err = tx.WithTx(ctx, func(ctx context.Context) error {
		if err := audit.Append(ctx, &domain.AuditEntry{ID: "t2", AgentID: "a1", CreatedAt: base}); err != nil {
			return err
		}
		if err := outbox.Publish(ctx, ev("t2")); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("fn error must be returned: %v", err)
	}
	if l, _ := audit.List(ctx, "", 10); len(l) != 1 {
		t.Fatalf("rolled back audit row persisted: %+v", l)
	}
	if r, _ := outbox.Get(ctx, "t2"); r != nil {
		t.Fatal("rolled back event persisted")
	}
	err = tx.WithTx(ctx, func(ctx context.Context) error {
		if err := audit.Append(ctx, &domain.AuditEntry{ID: "t3", AgentID: "a1", CreatedAt: base}); err != nil {
			return err
		}
		return outbox.Publish(ctx, ev("t1")) // duplicate id
	})
	if err == nil {
		t.Fatal("duplicate event must fail the transaction")
	}
	if l, _ := audit.List(ctx, "", 10); len(l) != 1 {
		t.Fatalf("audit row without its event persisted: %+v", l)
	}
}
