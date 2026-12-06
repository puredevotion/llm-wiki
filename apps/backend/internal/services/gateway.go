package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/repositories"
)

var (
	ErrApprovalNotFound = errors.New("approval not found")
	ErrNotPending       = errors.New("approval is not pending")
	ErrSelfApproval     = errors.New("an agent cannot decide its own approval request")
	ErrNotHuman         = errors.New("only a human principal may decide approvals")
	// ErrRequesterNotAuthorized: at execution time the requesting agent is
	// missing, revoked, or no longer holds the capability at approve or allow.
	// ErrCredentialArgs: a call with credential-looking top-level arguments
	// cannot be queued (secrets must never be stored in the approval queue).
	ErrCredentialArgs = errors.New("arguments contain credential-looking keys")
	// ErrArgsMismatch: the stored args no longer match the approved hash.
	ErrArgsMismatch           = errors.New("approval arguments do not match their recorded hash")
	ErrRequesterNotAuthorized = errors.New("requesting agent is no longer authorized for this capability")
)

// AgentLookup reloads an agent (including bootstrap agents) by id; nil when
// unknown.
type AgentLookup func(ctx context.Context, id string) (*domain.Agent, error)

// DefaultApprovalTTL is how long a parked call waits for a decision.
const DefaultApprovalTTL = 24 * time.Hour

// Executor runs a tool call that was approved and returns a short result
// status ("ok" or "error"). It is invoked at most once per approval.
type Executor func(ctx context.Context, a *domain.Approval) string

// GatewayService ties the policy engine to the approval queue and audit log.
type GatewayService struct {
	approvals repositories.ApprovalRepository
	audit     repositories.AuditRepository
	ttl       time.Duration
	now       func() time.Time

	mu       sync.RWMutex
	executor Executor
	lookup   AgentLookup
}

// SetAgentLookup installs the function used to reload the requester before
// an approved call runs. Without it approving fails closed.
func (g *GatewayService) SetAgentLookup(l AgentLookup) {
	g.mu.Lock()
	g.lookup = l
	g.mu.Unlock()
}

// requesterStillAuthorized reloads the requester and re-runs the policy.
func (g *GatewayService) requesterStillAuthorized(ctx context.Context, a *domain.Approval) (string, error) {
	g.mu.RLock()
	lookup := g.lookup
	g.mu.RUnlock()
	if lookup == nil {
		return "no agent lookup configured", nil
	}
	agent, err := lookup(ctx, a.AgentID)
	if err != nil {
		return "", err
	}
	if agent == nil {
		return "requesting agent not found", nil
	}
	if d := policy.Evaluate(agent, a.Capability, nil); d.Effect == policy.Deny {
		return d.Reason, nil
	}
	return "", nil
}

func NewGatewayService(approvals repositories.ApprovalRepository, audit repositories.AuditRepository) *GatewayService {
	return &GatewayService{approvals: approvals, audit: audit, ttl: DefaultApprovalTTL, now: time.Now}
}

// SetExecutor installs the function that runs approved calls.
func (g *GatewayService) SetExecutor(e Executor) {
	g.mu.Lock()
	g.executor = e
	g.mu.Unlock()
}

// NewRequestID returns an opaque id correlating audit rows with a call.
func NewRequestID() string { return randomHex(8) }

// Authorize evaluates the policy for one call.
func (g *GatewayService) Authorize(agent *domain.Agent, capability string, args map[string]any) policy.Decision {
	return policy.Evaluate(agent, capability, args)
}

// Park queues a call for approval. args must be a JSON object without
// credential-looking top-level keys (ErrCredentialArgs); it is stored as
// given together with the sha256 of its canonical form, which Decide
// verifies before execution.
func (g *GatewayService) Park(ctx context.Context, agent *domain.Agent, tool, capability string, args json.RawMessage) (*domain.Approval, error) {
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil {
		return nil, fmt.Errorf("arguments must be a JSON object: %w", err)
	}
	var bad []string
	for k := range m {
		if sensitiveKey.MatchString(k) {
			bad = append(bad, k)
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return nil, fmt.Errorf("%w (%s): remove them and call again; credentials are never queued for approval", ErrCredentialArgs, strings.Join(bad, ", "))
	}
	hash, _ := SummarizeArgs(args)
	now := g.now().UTC()
	a := &domain.Approval{
		ID: randomHex(8), AgentID: agent.ID, Tool: tool, Capability: capability,
		Args: args, ArgsHash: hash, Status: domain.ApprovalPending, CreatedAt: now, ExpiresAt: now.Add(g.ttl),
	}
	if err := g.approvals.Create(ctx, a); err != nil {
		return nil, err
	}
	return a, nil
}

// ListApprovals expires stale entries first, then lists newest first.
func (g *GatewayService) ListApprovals(ctx context.Context, status domain.ApprovalStatus, limit int) ([]*domain.Approval, error) {
	if _, err := g.approvals.ExpirePending(ctx, g.now()); err != nil {
		return nil, err
	}
	return g.approvals.List(ctx, status, clampLimit(limit))
}

// Decide approves or denies a pending call. Only a human principal may
// decide, and never its own request. When approving, the call is executed exactly once: only the caller
// that wins the atomic pending->approved transition runs the executor, and an
// execution failure is recorded, not retried.
func (g *GatewayService) Decide(ctx context.Context, decider *domain.Agent, id string, approve bool) (*domain.Approval, error) {
	if !decider.IsHuman() {
		return nil, ErrNotHuman
	}
	if _, err := g.approvals.ExpirePending(ctx, g.now()); err != nil {
		return nil, err
	}
	a, err := g.approvals.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, ErrApprovalNotFound
	}
	if a.AgentID == decider.ID {
		return nil, ErrSelfApproval
	}
	status := domain.ApprovalDenied
	var rejectReason string
	if approve {
		status = domain.ApprovalApproved
		// The requester may have been revoked or lost the grant since the
		// call was parked: re-check right before deciding to run it.
		if rejectReason, err = g.requesterStillAuthorized(ctx, a); err != nil {
			return nil, err
		}
		if rejectReason != "" {
			status = domain.ApprovalDenied
		}
	}
	won, err := g.approvals.Decide(ctx, id, status, decider.ID, g.now().UTC())
	if err != nil {
		return nil, err
	}
	if !won {
		return nil, fmt.Errorf("%w (status %s)", ErrNotPending, a.Status)
	}
	if rejectReason != "" {
		_ = g.approvals.SetResult(ctx, id, "rejected_policy")
		hash, summary := SummarizeArgs(a.Args)
		_ = g.Record(context.WithoutCancel(ctx), &domain.AuditEntry{
			AgentID: a.AgentID, Tool: a.Tool, Capability: a.Capability, Decision: "denied",
			ArgsHash: hash, ArgsSummary: summary, ResultStatus: "rejected_policy", RequestID: NewRequestID(), ApprovalID: id,
		})
		return nil, fmt.Errorf("%w: %s", ErrRequesterNotAuthorized, rejectReason)
	}
	if approve {
		a, err = g.approvals.FindByID(ctx, id)
		if err != nil {
			return nil, err
		}
		// Run exactly what was approved.
		if h, _ := SummarizeArgs(a.Args); h != a.ArgsHash {
			_ = g.approvals.SetResult(ctx, id, "rejected_args_mismatch")
			_ = g.Record(context.WithoutCancel(ctx), &domain.AuditEntry{
				AgentID: a.AgentID, Tool: a.Tool, Capability: a.Capability, Decision: "denied",
				ArgsHash: h, ResultStatus: "rejected_args_mismatch", RequestID: NewRequestID(), ApprovalID: id,
			})
			return nil, ErrArgsMismatch
		}
		result := "no_executor"
		g.mu.RLock()
		exec := g.executor
		g.mu.RUnlock()
		if exec != nil {
			result = exec(ctx, a)
		}
		if err := g.approvals.SetResult(ctx, id, result); err != nil {
			return nil, err
		}
		hash, summary := SummarizeArgs(a.Args)
		_ = g.Record(ctx, &domain.AuditEntry{
			AgentID: a.AgentID, Tool: a.Tool, Capability: a.Capability, Decision: "approved",
			ArgsHash: hash, ArgsSummary: summary, ResultStatus: result, RequestID: NewRequestID(), ApprovalID: id,
		})
	}
	return g.approvals.FindByID(ctx, id)
}

// Record appends an audit row, filling id and timestamp.
func (g *GatewayService) Record(ctx context.Context, e *domain.AuditEntry) error {
	if e.ID == "" {
		e.ID = randomHex(8)
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = g.now().UTC()
	}
	return g.audit.Append(ctx, e)
}

func (g *GatewayService) ListAudit(ctx context.Context, agentID string, limit int) ([]*domain.AuditEntry, error) {
	return g.audit.List(ctx, agentID, clampLimit(limit))
}

func clampLimit(n int) int {
	if n <= 0 {
		return 50
	}
	if n > 500 {
		return 500
	}
	return n
}

var sensitiveKey = regexp.MustCompile(`(?i)token|secret|password|passwd|authorization|api[_-]?key|credential`)

// SummarizeArgs returns a sha256 over the canonical args and a short,
// redacted, single-line summary of the top-level fields: key names and value
// shapes (type and length) only, with credential-looking keys masked. Argument
// content is never stored in the audit log.
func SummarizeArgs(args json.RawMessage) (hash, summary string) {
	var v any
	if len(args) == 0 || json.Unmarshal(args, &v) != nil {
		sum := sha256.Sum256(args)
		return hex.EncodeToString(sum[:]), ""
	}
	canon, _ := json.Marshal(v)
	sum := sha256.Sum256(canon)
	hash = hex.EncodeToString(sum[:])
	m, ok := v.(map[string]any)
	if !ok {
		return hash, ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+summarizeValue(k, m[k]))
	}
	summary = strings.Join(parts, " ")
	if r := []rune(summary); len(r) > 300 {
		summary = string(r[:300]) + "..."
	}
	return hash, summary
}

func summarizeValue(key string, v any) string {
	if sensitiveKey.MatchString(key) {
		return "[redacted]"
	}
	// Only shape is recorded, never content, so free text cannot leak secrets.
	switch t := v.(type) {
	case string:
		return fmt.Sprintf("str(%d)", len([]rune(t)))
	case map[string]any:
		return fmt.Sprintf("obj(%d)", len(t))
	case []any:
		return fmt.Sprintf("list(%d)", len(t))
	case nil:
		return "null"
	case bool:
		return fmt.Sprint(t)
	default:
		return "num"
	}
}
