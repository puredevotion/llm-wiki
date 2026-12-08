// Package memory provides in-memory implementations of the agent-safety
// repositories for tests and ephemeral runs.
package memory

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

type Store struct {
	mu        sync.Mutex
	agents    map[string]*domain.Agent
	approvals map[string]*domain.Approval
	audit     []*domain.AuditEntry
	events    []*eventRow
	txMu      sync.Mutex
	projects  map[string]*domain.Project
	tasks     map[string]*domain.Task

	companies    map[string]*domain.Company
	timeline     map[string]*domain.Event
	companyLinks map[linkKey]domain.EventLink
	projectLinks map[linkKey]domain.EventLink
	actorLinks   map[linkKey]domain.EventLink
	connectors   map[string]*domain.Connector
	haSync       map[haSyncKey]*domain.HASyncItem
	haUnlinked   map[haUnlinkedKey]*domain.HASyncUnlinked
	messages     map[msgKey]*domain.Message
	msgSeq       int64
}

func NewStore() *Store {
	return &Store{agents: map[string]*domain.Agent{}, approvals: map[string]*domain.Approval{},
		projects: map[string]*domain.Project{}, tasks: map[string]*domain.Task{},
		companies: map[string]*domain.Company{}, timeline: map[string]*domain.Event{},
		companyLinks: map[linkKey]domain.EventLink{}, projectLinks: map[linkKey]domain.EventLink{}, actorLinks: map[linkKey]domain.EventLink{},
		connectors: map[string]*domain.Connector{}, haSync: map[haSyncKey]*domain.HASyncItem{},
		haUnlinked: map[haUnlinkedKey]*domain.HASyncUnlinked{}}
}

type Agents struct{ *Store }
type Approvals struct{ *Store }
type Audit struct{ *Store }

func (s *Store) Agents() Agents       { return Agents{s} }
func (s *Store) Approvals() Approvals { return Approvals{s} }
func (s *Store) Audit() Audit         { return Audit{s} }

func cloneAgent(a *domain.Agent) *domain.Agent {
	c := *a
	c.Grants = append([]domain.Grant(nil), a.Grants...)
	if c.Kind == "" {
		c.Kind = domain.AgentMachine
	}
	return &c
}

func (r Agents) Save(_ context.Context, a *domain.Agent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, other := range r.agents {
		if id != a.ID && (other.Name == a.Name || other.TokenHash == a.TokenHash) {
			return fmt.Errorf("agent name or token hash already in use")
		}
	}
	r.agents[a.ID] = cloneAgent(a)
	return nil
}

func (r Agents) FindByID(_ context.Context, id string) (*domain.Agent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.agents[id]; ok {
		return cloneAgent(a), nil
	}
	return nil, nil
}

func (r Agents) FindByTokenHash(_ context.Context, tokenHash string) (*domain.Agent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range r.agents {
		if a.TokenHash == tokenHash {
			return cloneAgent(a), nil
		}
	}
	return nil, nil
}

func (r Agents) List(_ context.Context) ([]*domain.Agent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*domain.Agent, 0, len(r.agents))
	for _, a := range r.agents {
		out = append(out, cloneAgent(a))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (r Agents) SetStatus(_ context.Context, id string, status domain.AgentStatus) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.agents[id]
	if !ok {
		return false, nil
	}
	a.Status = status
	return true, nil
}

func cloneApproval(a *domain.Approval) *domain.Approval {
	c := *a
	c.Args = append([]byte(nil), a.Args...)
	if a.DecidedAt != nil {
		t := *a.DecidedAt
		c.DecidedAt = &t
	}
	return &c
}

func (r Approvals) Create(_ context.Context, a *domain.Approval) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.approvals[a.ID]; ok {
		return fmt.Errorf("approval %s already exists", a.ID)
	}
	r.approvals[a.ID] = cloneApproval(a)
	return nil
}

func (r Approvals) FindByID(_ context.Context, id string) (*domain.Approval, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.approvals[id]; ok {
		return cloneApproval(a), nil
	}
	return nil, nil
}

func (r Approvals) List(_ context.Context, status domain.ApprovalStatus, limit int) ([]*domain.Approval, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.Approval
	for _, a := range r.approvals {
		if status == "" || a.Status == status {
			out = append(out, cloneApproval(a))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (r Approvals) Decide(_ context.Context, id string, status domain.ApprovalStatus, by string, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.approvals[id]
	if !ok || a.Status != domain.ApprovalPending {
		return false, nil
	}
	a.Status, a.DecidedBy = status, by
	a.DecidedAt = &at
	return true, nil
}

func (r Approvals) SetResult(_ context.Context, id, resultStatus string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.approvals[id]; ok {
		a.ResultStatus = resultStatus
	}
	return nil
}

func (r Approvals) Reopen(_ context.Context, id string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.approvals[id]
	if !ok || a.Status != domain.ApprovalApproved {
		return false, nil
	}
	a.Status, a.DecidedBy, a.DecidedAt, a.ResultStatus = domain.ApprovalPending, "", nil, ""
	return true, nil
}

func (r Approvals) ExpirePending(_ context.Context, now time.Time) ([]*domain.Approval, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.Approval
	for _, a := range r.approvals {
		if a.Status == domain.ApprovalPending && !a.ExpiresAt.After(now) {
			a.Status = domain.ApprovalExpired
			out = append(out, cloneApproval(a))
		}
	}
	return out, nil
}

func (r Audit) Append(_ context.Context, e *domain.AuditEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := *e
	r.audit = append(r.audit, &c)
	return nil
}

func (r Audit) List(_ context.Context, agentID string, limit int) ([]*domain.AuditEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.AuditEntry
	for i := len(r.audit) - 1; i >= 0; i-- {
		if agentID == "" || r.audit[i].AgentID == agentID {
			c := *r.audit[i]
			out = append(out, &c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
