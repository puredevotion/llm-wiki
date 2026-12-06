package memory

import (
	"context"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func TestAgentContract(t *testing.T)    { repotest.AgentContract(t, NewStore().Agents()) }
func TestApprovalContract(t *testing.T) { repotest.ApprovalContract(t, NewStore().Approvals()) }
func TestAuditContract(t *testing.T)    { repotest.AuditContract(t, NewStore().Audit()) }

func TestUniqueAgentsAndDuplicateApproval(t *testing.T) {
	s := NewStore()
	ctx := context.Background()
	if err := s.Agents().Save(ctx, &domain.Agent{ID: "1", Name: "n", TokenHash: "h"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Agents().Save(ctx, &domain.Agent{ID: "2", Name: "n", TokenHash: "h2"}); err == nil {
		t.Error("duplicate name must fail")
	}
	if err := s.Approvals().Create(ctx, &domain.Approval{ID: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Approvals().Create(ctx, &domain.Approval{ID: "x"}); err == nil {
		t.Error("duplicate approval must fail")
	}
}
