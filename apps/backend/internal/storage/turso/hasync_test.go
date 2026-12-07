package turso

import (
	"context"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func TestHASyncContract(t *testing.T) { repotest.HASyncContract(t, setupAgentDB(t).HASync()) }

func TestHASyncRejectsUnknownStateAndDuplicateHAItem(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	if err := s.HASync().Save(ctx, &domain.HASyncItem{Kind: domain.HASyncTask, KBID: "a", HAEntity: "todo.x", HAUID: "u", State: "bogus"}); err == nil {
		t.Error("state must be constrained")
	}
	ok := &domain.HASyncItem{Kind: domain.HASyncTask, KBID: "a", HAEntity: "todo.x", HAUID: "u"}
	if err := s.HASync().Save(ctx, ok); err != nil {
		t.Fatal(err)
	}
	dup := &domain.HASyncItem{Kind: domain.HASyncTask, KBID: "b", HAEntity: "todo.x", HAUID: "u"}
	if err := s.HASync().Save(ctx, dup); err == nil {
		t.Error("one HA item must not map to two kbase items")
	}
	s.db.Close()
	if _, err := s.HASync().List(ctx, domain.HASyncTask); err == nil {
		t.Error("list must surface store errors")
	}
}
