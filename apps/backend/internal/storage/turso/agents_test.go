package turso

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func setupAgentDB(t *testing.T) *Store {
	store, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)
	if err := store.MigrateDir(context.Background(), "../../../migrations"); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestAgentContract(t *testing.T)    { repotest.AgentContract(t, setupAgentDB(t).Agents()) }
func TestApprovalContract(t *testing.T) { repotest.ApprovalContract(t, setupAgentDB(t).Approvals()) }
func TestAuditContract(t *testing.T)    { repotest.AuditContract(t, setupAgentDB(t).Audit()) }

func TestAuditLogIsAppendOnly(t *testing.T) {
	store := setupAgentDB(t)
	ctx := context.Background()
	if err := store.Audit().Append(ctx, &domain.AuditEntry{ID: "1", AgentID: "a", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE audit_log SET decision = 'x'"); err == nil {
		t.Error("update must be rejected")
	}
	if _, err := store.db.ExecContext(ctx, "DELETE FROM audit_log"); err == nil {
		t.Error("delete must be rejected")
	}
}

func TestMigrateDirErrors(t *testing.T) {
	store, cleanup := setupTestDB(t)
	defer cleanup()
	if err := store.MigrateDir(context.Background(), "[bad"); err == nil {
		t.Error("bad glob must fail")
	}
	dir := t.TempDir()
	if err := store.MigrateDir(context.Background(), dir); err != nil {
		t.Errorf("empty dir ok: %v", err)
	}
}
