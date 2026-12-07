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
	// ErrRetryLater: the approved call hit its send rate limit and did not
	// run; the approval is pending again, to be approved once more later.
	ErrRetryLater = errors.New("send rate limit reached: nothing was sent and the request is pending again; approve it again later")
)

// ResultRateLimited is the executor result of an approved call that was
// refused by a send rate limit before anything ran. Decide reopens it instead
// of closing it, so an approved backlog over the limit is not lost.
const ResultRateLimited = "rate_limited"

// AgentLookup reloads an agent (including bootstrap agents) by id; nil when
// unknown.
type AgentLookup func(ctx context.Context, id string) (*domain.Agent, error)

// SystemDecider is recorded as decided_by when an approval expires.
const SystemDecider = "system"

// DefaultApprovalTTL is how long a parked call waits for a decision.
const DefaultApprovalTTL = 24 * time.Hour

// Executor runs a tool call that was approved and returns a short result
// status ("ok", "error", or ResultRateLimited when nothing ran). It is invoked
// at most once per approval decision.
type Executor func(ctx context.Context, a *domain.Approval) string

// GatewayService ties the policy engine to the approval queue and audit log.
type GatewayService struct {
	approvals repositories.ApprovalRepository
	audit     repositories.AuditRepository
	ttl       time.Duration
	now       func() time.Time
	tx        repositories.Transactor
	events    repositories.EventPublisher

	mu       sync.RWMutex
	executor Executor
	lookup   AgentLookup
	capFor   CapabilityFunc
}

// CapabilityFunc maps a tool call to its capability, as the gate does when it parks it.
type CapabilityFunc func(tool string, args json.RawMessage) string

// SetCapabilityCheck installs the mapping Decide re-derives the capability with before running an
// approved call: the stored tool and capability are not covered by the args hash.
func (g *GatewayService) SetCapabilityCheck(f CapabilityFunc) {
	g.mu.Lock()
	g.capFor = f
	g.mu.Unlock()
}

// WithEvents turns on domain events: every audit row, approval and approval
// decision is written to the outbox in the same transaction as the row it
// describes. Without it the gateway only audits (events are optional so
// existing wiring keeps working).
func (g *GatewayService) WithEvents(tx repositories.Transactor, pub repositories.EventPublisher) *GatewayService {
	g.tx, g.events = tx, pub
	return g
}

// inTx runs fn atomically when events are enabled, else directly.
func (g *GatewayService) inTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if g.tx == nil || g.events == nil {
		return fn(ctx)
	}
	return g.tx.WithTx(ctx, fn)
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
	requestID := ""
	if info, ok := CallFrom(ctx); ok {
		requestID = info.RequestID
	}
	err := g.inTx(ctx, func(ctx context.Context) error {
		if err := g.approvals.Create(ctx, a); err != nil {
			return err
		}
		if g.events == nil {
			return nil
		}
		return g.events.Publish(ctx, &domain.DomainEvent{
			ID: randomHex(8), Type: domain.EventApprovalRequested, ActorID: agent.ID, SubjectID: a.ID, SubjectKind: "approval",
			OccurredAt: now, RequestID: requestID,
			Payload: mustJSON(map[string]any{"tool": tool, "capability": capability, "args_hash": hash, "expires_at": a.ExpiresAt, "agent_id": agent.ID}),
		})
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// expire moves stale pending approvals to expired and audits each one once.
func (g *GatewayService) expire(ctx context.Context) error {
	// State change, audit rows and events commit together: when an event
	// cannot be written the approvals stay pending and expire on the next
	// call.
	return g.inTx(context.WithoutCancel(ctx), func(ctx context.Context) error {
		expired, err := g.approvals.ExpirePending(ctx, g.now())
		if err != nil {
			return err
		}
		for _, a := range expired {
			if g.events != nil {
				if err := g.recordDecisionErr(ctx, a, "expired", "expired", SystemDecider); err != nil {
					return err
				}
				continue
			}
			g.recordDecision(ctx, a, "expired", "expired", SystemDecider)
		}
		return nil
	})
}

// recordDecision appends the audit row (and event) of an approval decision.
// It outlives the request context; a failure is returned to nobody but is
// never silent in the approval itself (status and decided_by are stored there
// too).
func (g *GatewayService) recordDecision(ctx context.Context, a *domain.Approval, decision, result, by string) {
	_ = g.recordDecisionErr(context.WithoutCancel(ctx), a, decision, result, by)
}

// recordDecisionErr writes the decision's audit row and domain event in one
// transaction (joining one already in ctx).
func (g *GatewayService) recordDecisionErr(ctx context.Context, a *domain.Approval, decision, result, by string) error {
	e := &domain.AuditEntry{
		AgentID: a.AgentID, Tool: a.Tool, Capability: a.Capability, Decision: decision,
		ArgsHash: a.ArgsHash, ResultStatus: result, RequestID: NewRequestID(), ApprovalID: a.ID, DecidedBy: by,
	}
	return g.write(ctx, e, decisionEvent(a, decision, result, by))
}

// decisionEvent maps a decision audit row to its domain event: the first row
// of a decision (approved/denied/expired) is approval.decided, the post
// execution row of an approved call is approval.executed.
func decisionEvent(a *domain.Approval, decision, result, by string) *domain.DomainEvent {
	typ := domain.EventApprovalDecided
	if decision == "approved" && result != "approved" {
		typ = domain.EventApprovalExecuted
	}
	return &domain.DomainEvent{
		Type: typ, ActorID: by, SubjectID: a.ID, SubjectKind: "approval",
		Payload: mustJSON(map[string]any{"decision": decision, "result": result, "tool": a.Tool, "capability": a.Capability, "agent_id": a.AgentID, "approval_id": a.ID}),
	}
}

// write appends the audit row and, when events are enabled and ev is not
// nil, the event, atomically. The event takes its time and request id from
// the audit row.
func (g *GatewayService) write(ctx context.Context, e *domain.AuditEntry, ev *domain.DomainEvent) error {
	if e.ID == "" {
		e.ID = randomHex(8)
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = g.now().UTC()
	}
	if g.events == nil || ev == nil {
		return g.audit.Append(ctx, e)
	}
	ev.ID, ev.OccurredAt, ev.RequestID = randomHex(8), e.CreatedAt, e.RequestID
	return g.inTx(ctx, func(ctx context.Context) error {
		if err := g.audit.Append(ctx, e); err != nil {
			return err
		}
		return g.events.Publish(ctx, ev)
	})
}

// ListApprovals expires stale entries first, then lists newest first.
func (g *GatewayService) ListApprovals(ctx context.Context, status domain.ApprovalStatus, limit int) ([]*domain.Approval, error) {
	if err := g.expire(ctx); err != nil {
		return nil, err
	}
	return g.approvals.List(ctx, status, clampLimit(limit))
}

// CountPending returns how many approvals still await a decision, after
// expiring stale ones.
func (g *GatewayService) CountPending(ctx context.Context) (int, error) {
	if err := g.expire(ctx); err != nil {
		return 0, err
	}
	list, err := g.approvals.List(ctx, domain.ApprovalPending, 0)
	return len(list), err
}

// Decide approves or denies a pending call. Only a human principal may
// decide, and never its own request. When approving, the call is executed exactly once: only the caller
// that wins the atomic pending->approved transition runs the executor, and an
// execution failure is recorded, not retried. The exception is a call refused
// by a send rate limit (nothing ran): it goes back to pending (ErrRetryLater).
func (g *GatewayService) Decide(ctx context.Context, decider *domain.Agent, id string, approve bool) (*domain.Approval, error) {
	if !decider.IsHuman() {
		return nil, ErrNotHuman
	}
	if err := g.expire(ctx); err != nil {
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
	var won bool
	if approve && rejectReason == "" {
		won, err = g.approvals.Decide(ctx, id, status, decider.ID, g.now().UTC())
	} else {
		// Denials: the state change, its audit row and its event commit
		// together.
		result := "denied"
		if rejectReason != "" {
			result = "rejected_policy"
		}
		err = g.inTx(context.WithoutCancel(ctx), func(ctx context.Context) error {
			var derr error
			if won, derr = g.approvals.Decide(ctx, id, status, decider.ID, g.now().UTC()); derr != nil || !won {
				return derr
			}
			if rejectReason != "" {
				if derr = g.approvals.SetResult(ctx, id, result); derr != nil {
					return derr
				}
			}
			return g.recordDecisionErr(ctx, a, "denied", result, decider.ID)
		})
	}
	if err != nil {
		return nil, err
	}
	if !won {
		return nil, fmt.Errorf("%w (status %s)", ErrNotPending, a.Status)
	}
	if rejectReason != "" {
		return nil, fmt.Errorf("%w: %s", ErrRequesterNotAuthorized, rejectReason)
	}
	if !approve {
		return g.approvals.FindByID(ctx, id)
	}
	if approve {
		a, err = g.approvals.FindByID(ctx, id)
		if err != nil {
			return nil, err
		}
		// Run exactly what was approved: the args, and the tool and capability the approver saw.
		g.mu.RLock()
		capFor := g.capFor
		g.mu.RUnlock()
		h, _ := SummarizeArgs(a.Args)
		if h != a.ArgsHash || (capFor != nil && capFor(a.Tool, a.Args) != a.Capability) {
			_ = g.approvals.SetResult(ctx, id, "rejected_args_mismatch")
			g.recordDecision(ctx, a, "denied", "rejected_args_mismatch", decider.ID)
			return nil, ErrArgsMismatch
		}
		// The decision is on record before the call runs.
		g.recordDecision(ctx, a, "approved", "approved", decider.ID)
		result := "no_executor"
		g.mu.RLock()
		exec := g.executor
		g.mu.RUnlock()
		if exec != nil {
			// The call runs as its requester so services attribute what it
			// does (for example an ingestion) to that agent.
			result = exec(WithCall(ctx, CallInfo{AgentID: a.AgentID, RequestID: "exec_" + a.ID}), a)
		}
		if result == ResultRateLimited {
			g.recordDecision(ctx, a, "approved", result, decider.ID)
			if _, err := g.approvals.Reopen(ctx, id); err != nil {
				return nil, err
			}
			return nil, ErrRetryLater
		}
		if err := g.approvals.SetResult(ctx, id, result); err != nil {
			return nil, err
		}
		g.recordDecision(ctx, a, "approved", result, decider.ID)
	}
	return g.approvals.FindByID(ctx, id)
}

// emitsToolCalled reports whether an audit row also becomes an
// agent.tool_called event. "attempt" rows are the fail-closed preflight of a
// call that gets its own result row, and successful reads (for example the
// web UI polling) would flood the activity feed and timeline; both stay in
// the audit log only. Denied and failed reads are still events.
func emitsToolCalled(e *domain.AuditEntry) bool {
	if e.ResultStatus == "attempt" {
		return false
	}
	return !(policy.IsReadCapability(e.Capability) && e.ResultStatus == "ok")
}

// Record appends an audit row, filling id and timestamp, and (with events
// enabled) the agent.tool_called event in the same transaction; see
// emitsToolCalled for which rows emit.
func (g *GatewayService) Record(ctx context.Context, e *domain.AuditEntry) error {
	var ev *domain.DomainEvent
	if e.AgentID != "" && emitsToolCalled(e) {
		ev = &domain.DomainEvent{
			Type: domain.EventAgentToolCalled, ActorID: e.AgentID, SubjectID: e.Tool, SubjectKind: "tool",
			Payload: mustJSON(map[string]any{
				"tool": e.Tool, "capability": e.Capability, "decision": e.Decision, "result": e.ResultStatus,
				"args_hash": e.ArgsHash, "args_summary": e.ArgsSummary, "approval_id": e.ApprovalID,
			}),
		}
	}
	return g.write(ctx, e, ev)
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
