package repositories

import (
	"context"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

// AgentRepository persists agent identities and their grants. Lookups return
// (nil, nil) when nothing matches.
type AgentRepository interface {
	// Save upserts the agent and replaces its grants.
	Save(ctx context.Context, agent *domain.Agent) error
	FindByID(ctx context.Context, id string) (*domain.Agent, error)
	// FindByTokenHash is an indexed lookup (token_hash is UNIQUE).
	FindByTokenHash(ctx context.Context, tokenHash string) (*domain.Agent, error)
	// List returns all agents (including revoked) oldest first, with grants.
	List(ctx context.Context) ([]*domain.Agent, error)
	// SetStatus reports whether an agent with that id existed.
	SetStatus(ctx context.Context, id string, status domain.AgentStatus) (bool, error)
}

// ApprovalRepository persists parked tool calls.
type ApprovalRepository interface {
	Create(ctx context.Context, approval *domain.Approval) error
	FindByID(ctx context.Context, id string) (*domain.Approval, error)
	// List returns newest first; an empty status means all statuses.
	List(ctx context.Context, status domain.ApprovalStatus, limit int) ([]*domain.Approval, error)
	// Decide atomically moves a pending approval to approved or denied. It
	// reports false when the approval was not pending, so exactly one caller
	// wins a race.
	Decide(ctx context.Context, id string, status domain.ApprovalStatus, by string, at time.Time) (bool, error)
	SetResult(ctx context.Context, id, resultStatus string) error
	// Reopen atomically moves an approved approval back to pending, clearing
	// its decision and result, for a call that never ran (rate limited). It
	// reports false when the approval was not approved.
	Reopen(ctx context.Context, id string) (bool, error)
	// ExpirePending marks pending approvals whose expiry is at or before now
	// as expired and returns exactly the approvals it changed.
	ExpirePending(ctx context.Context, now time.Time) ([]*domain.Approval, error)
}

// AuditRepository is append-only: there is no update or delete.
type AuditRepository interface {
	Append(ctx context.Context, entry *domain.AuditEntry) error
	// List returns newest first; an empty agentID means all agents.
	List(ctx context.Context, agentID string, limit int) ([]*domain.AuditEntry, error)
}
