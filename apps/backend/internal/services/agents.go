package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/repositories"
)

// BootstrapAgentID is the identity of the machine agent backed by
// KBASE_AGENT_TOKEN.
const BootstrapAgentID = "admin"

// HumanBootstrapID is the identity of the human principal backed by
// KBASE_HUMAN_TOKEN.
const HumanBootstrapID = "owner"

// HashToken returns the hex sha256 of a bearer token. Tokens are only ever
// stored and compared in this form.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func mustRandom(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand unavailable: %v", err))
	}
	return b
}

func randomHex(n int) string { return hex.EncodeToString(mustRandom(n)) }

// AgentService authenticates agents and manages DB-backed identities. The
// token configured through KBASE_AGENT_TOKEN is kept as a bootstrap "admin"
// agent so existing installs keep working.
type AgentService struct {
	repo          repositories.AgentRepository
	bootstrapHash string
	humanHash     string
	now           func() time.Time
	actors        repositories.ActorRepository
	tx            repositories.Transactor
	events        repositories.EventPublisher
}

// AgentOption customises NewAgentService.
type AgentOption func(s *AgentService, bootstrapToken string)

// WithHumanToken registers an in-memory human principal for token. It is
// skipped (fails closed) when token is empty or equal to the machine
// bootstrap token.
func WithHumanToken(token string) AgentOption {
	return func(s *AgentService, bootstrapToken string) {
		if token == "" || token == bootstrapToken {
			return
		}
		s.humanHash = HashToken(token)
	}
}

// WithActors links every agent to a domain.Actor row (same id), so activity
// and the graph can name who did what.
func WithActors(actors repositories.ActorRepository) AgentOption {
	return func(s *AgentService, _ string) { s.actors = actors }
}

// WithAgentEvents makes Create and Revoke publish agent.created and
// agent.revoked in the same transaction as the change.
func WithAgentEvents(tx repositories.Transactor, pub repositories.EventPublisher) AgentOption {
	return func(s *AgentService, _ string) { s.tx, s.events = tx, pub }
}

// actorFor is the identity-link row of an agent: machine agents are "agent"
// actors, human principals are "person" actors.
func actorFor(a *domain.Agent) *domain.Actor {
	kind := "agent"
	if a.IsHuman() {
		kind = "person"
	}
	return &domain.Actor{ID: a.ID, Kind: kind, DisplayName: a.Name, CreatedAt: a.CreatedAt}
}

// SyncBootstrapActors saves actor rows for the configured bootstrap agents
// (admin, owner). It is idempotent and meant to run at startup.
func (s *AgentService) SyncBootstrapActors(ctx context.Context) error {
	if s.actors == nil {
		return nil
	}
	var boot []*domain.Agent
	if s.bootstrapHash != "" {
		boot = append(boot, s.bootstrapAgent())
	}
	if s.humanHash != "" {
		boot = append(boot, s.humanAgent())
	}
	for _, a := range boot {
		act := actorFor(a)
		act.CreatedAt = s.now().UTC()
		if err := s.actors.Save(ctx, act); err != nil {
			return fmt.Errorf("save bootstrap actor %s: %w", a.ID, err)
		}
	}
	return nil
}

// inTx runs fn atomically when events are enabled, else directly.
func (s *AgentService) inTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if s.tx == nil || s.events == nil {
		return fn(ctx)
	}
	return s.tx.WithTx(ctx, fn)
}

func (s *AgentService) publish(ctx context.Context, typ, actorID, subjectID string, payload map[string]any) error {
	if s.events == nil {
		return nil
	}
	b, _ := json.Marshal(payload)
	return s.events.Publish(ctx, &domain.DomainEvent{
		ID: randomHex(8), Type: typ, ActorID: actorID, SubjectID: subjectID, SubjectKind: "agent",
		OccurredAt: s.now().UTC(), Payload: b,
	})
}

// NewAgentService builds the service. An empty bootstrapToken disables the
// bootstrap machine agent.
func NewAgentService(repo repositories.AgentRepository, bootstrapToken string, opts ...AgentOption) *AgentService {
	s := &AgentService{repo: repo, now: time.Now}
	if bootstrapToken != "" {
		s.bootstrapHash = HashToken(bootstrapToken)
	}
	for _, o := range opts {
		o(s, bootstrapToken)
	}
	return s
}

func (s *AgentService) bootstrapAgent() *domain.Agent {
	return &domain.Agent{
		ID: BootstrapAgentID, Name: BootstrapAgentID, Kind: domain.AgentMachine, TokenHash: s.bootstrapHash, Status: domain.AgentActive,
		Grants: []domain.Grant{{Pattern: "kb.*", Tier: domain.TierAllow}},
	}
}

// humanAgent holds the admin namespace (by exact name) plus kb.* and the
// connector namespaces (gmail.*, calendar.*, signal.*, whatsapp.*) at allow: a
// creator can only delegate what it holds, so without them the owner could
// not create any useful agent. Delegating these at allow does not skip the
// human for world-changing actions: policy.Floor parks sends, calendar edits
// and deletes for approval whatever the wildcard grant tier. Only an agent
// holding an exact allow grant for signal.send or whatsapp.send skips that.
func (s *AgentService) humanAgent() *domain.Agent {
	grants := []domain.Grant{{Pattern: "kb.*", Tier: domain.TierAllow}}
	for _, p := range []string{"gmail.*", "calendar.*", "signal.*", "whatsapp.*"} {
		grants = append(grants, domain.Grant{Pattern: p, Tier: domain.TierAllow})
	}
	for _, c := range policy.AdminCapabilities() {
		grants = append(grants, domain.Grant{Pattern: c, Tier: domain.TierAllow})
	}
	return &domain.Agent{
		ID: HumanBootstrapID, Name: HumanBootstrapID, Kind: domain.AgentHuman, TokenHash: s.humanHash, Status: domain.AgentActive,
		Grants: grants,
	}
}

func reservedName(name string) bool { return name == BootstrapAgentID || name == HumanBootstrapID }

// Authenticate resolves a bearer token to an active agent, or nil when the
// token is unknown or revoked. All hash comparisons are constant time.
func (s *AgentService) Authenticate(ctx context.Context, token string) (*domain.Agent, error) {
	if token == "" {
		return nil, nil
	}
	h := []byte(HashToken(token))
	if s.bootstrapHash != "" && subtle.ConstantTimeCompare(h, []byte(s.bootstrapHash)) == 1 {
		return s.bootstrapAgent(), nil
	}
	if s.humanHash != "" && subtle.ConstantTimeCompare(h, []byte(s.humanHash)) == 1 {
		return s.humanAgent(), nil
	}
	// Indexed lookup by hash (token_hash is UNIQUE). The hash of a random
	// 256-bit token is not guessable, so the lookup does not need a
	// constant-time scan.
	found, err := s.repo.FindByTokenHash(ctx, string(h))
	if err != nil {
		return nil, err
	}
	if found == nil || found.Status != domain.AgentActive {
		return nil, nil
	}
	return found, nil
}

var (
	// ErrAgentAdminForbidden: only an active human principal holding
	// admin.agents:manage may create or revoke agents.
	ErrAgentAdminForbidden = errors.New("only a human principal with admin.agents:manage may manage agents")
	// ErrGrantExceedsCreator: a creator may only hand out what it holds at
	// allow tier itself.
	ErrGrantExceedsCreator = errors.New("grant exceeds the creator's own allow-tier capabilities")
	// ErrInvalidAgent wraps request validation failures.
	ErrInvalidAgent  = errors.New("invalid agent request")
	ErrAgentNotFound = errors.New("agent not found")
)

// NewAgent describes an agent to create. An empty Kind means machine.
type NewAgent struct {
	Name   string           `json:"name"`
	Kind   domain.AgentKind `json:"kind,omitempty"`
	Grants []domain.Grant   `json:"grants"`
}

func canManageAgents(a *domain.Agent) bool {
	return a.IsHuman() && policy.Evaluate(a, policy.CapAgentsManage, nil).Effect == policy.Allow
}

// Create registers a new agent on behalf of creator and returns its token.
// The token is shown once; only its hash is stored. creator must be a human
// agent manager, and every allow or approve grant must be covered by the
// creator's own allow-tier grants (see canDelegate).
func (s *AgentService) Create(ctx context.Context, creator *domain.Agent, req NewAgent) (*domain.Agent, string, error) {
	if !canManageAgents(creator) {
		return nil, "", ErrAgentAdminForbidden
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, "", fmt.Errorf("%w: name is required", ErrInvalidAgent)
	}
	if reservedName(name) {
		return nil, "", fmt.Errorf("%w: name %q is reserved", ErrInvalidAgent, name)
	}
	kind := req.Kind
	if kind == "" {
		kind = domain.AgentMachine
	}
	if !kind.Valid() {
		return nil, "", fmt.Errorf("%w: kind %q: want machine or human", ErrInvalidAgent, kind)
	}
	if err := policy.ValidateGrants(req.Grants); err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrInvalidAgent, err)
	}
	for _, g := range req.Grants {
		if !canDelegate(creator, g) {
			return nil, "", fmt.Errorf("%w: %s at %s", ErrGrantExceedsCreator, g.Pattern, g.Tier)
		}
	}
	token := "kb_" + base64.RawURLEncoding.EncodeToString(mustRandom(32))
	a := &domain.Agent{ID: randomHex(8), Name: name, Kind: kind, TokenHash: HashToken(token), Status: domain.AgentActive,
		CreatedBy: creator.ID, CreatedAt: s.now().UTC(), Grants: req.Grants}
	err := s.inTx(ctx, func(ctx context.Context) error {
		if err := s.repo.Save(ctx, a); err != nil {
			return err
		}
		if s.actors != nil {
			if err := s.actors.Save(ctx, actorFor(a)); err != nil {
				return fmt.Errorf("save actor: %w", err)
			}
		}
		return s.publish(ctx, domain.EventAgentCreated, creator.ID, a.ID, map[string]any{"name": a.Name, "kind": string(a.Kind), "grants": len(a.Grants)})
	})
	if err != nil {
		return nil, "", err
	}
	return a, token, nil
}

func hasWildcard(p string) bool { return strings.ContainsAny(p, "*?[\\") }

// literalPrefix is p up to its first wildcard character.
func literalPrefix(p string) string {
	if i := strings.IndexAny(p, "*?[\\"); i >= 0 {
		return p[:i]
	}
	return p
}

// covers reports whether every name matched by inner is matched by outer.
// It is deliberately conservative: inner may only use '*' wildcards and
// outer must be inner itself or end in a single trailing '*'.
func covers(outer, inner string) bool {
	if strings.ContainsAny(inner, "?[\\") {
		return false
	}
	if outer == inner {
		return true
	}
	prefix, ok := strings.CutSuffix(outer, "*")
	return ok && !hasWildcard(prefix) && strings.HasPrefix(inner, prefix)
}

// overlaps reports whether some capability name may match both patterns
// (conservative: true when unsure).
func overlaps(a, b string) bool {
	if a == b {
		return true
	}
	switch wa, wb := hasWildcard(a), hasWildcard(b); {
	case wa && wb:
		pa, pb := literalPrefix(a), literalPrefix(b)
		return strings.HasPrefix(pa, pb) || strings.HasPrefix(pb, pa)
	case wa:
		ok, _ := path.Match(a, b)
		return ok
	case wb:
		ok, _ := path.Match(b, a)
		return ok
	}
	return false
}

// canDelegate reports whether creator may hand out grant g. Deny grants only
// restrict and are always allowed. An exact allow/approve grant must be
// allowed for the creator by the policy engine. A wildcard grant must be
// covered by one of the creator's allow grants and must not overlap any of
// the creator's approve or deny grants, so it can never reach a capability
// the creator itself cannot use freely.
func canDelegate(creator *domain.Agent, g domain.Grant) bool {
	if g.Tier == domain.TierDeny {
		return true
	}
	if !hasWildcard(g.Pattern) {
		return policy.Evaluate(creator, g.Pattern, nil).Effect == policy.Allow
	}
	covered := false
	for _, cg := range creator.Grants {
		switch cg.Tier {
		case domain.TierAllow:
			covered = covered || covers(cg.Pattern, g.Pattern)
		case domain.TierApprove, domain.TierDeny:
			if overlaps(cg.Pattern, g.Pattern) {
				return false
			}
		}
	}
	return covered
}

// Lookup returns the current state of an agent by id, including the
// bootstrap agents, or nil when unknown. Use it to re-check a principal.
func (s *AgentService) Lookup(ctx context.Context, id string) (*domain.Agent, error) {
	switch {
	case id == BootstrapAgentID && s.bootstrapHash != "":
		return s.bootstrapAgent(), nil
	case id == HumanBootstrapID && s.humanHash != "":
		return s.humanAgent(), nil
	case reservedName(id):
		return nil, nil
	}
	return s.repo.FindByID(ctx, id)
}

// List returns DB-managed agents plus the bootstrap agent.
func (s *AgentService) List(ctx context.Context) ([]*domain.Agent, error) {
	agents, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	var boot []*domain.Agent
	if s.bootstrapHash != "" {
		boot = append(boot, s.bootstrapAgent())
	}
	if s.humanHash != "" {
		boot = append(boot, s.humanAgent())
	}
	return append(boot, agents...), nil
}

// Revoke disables an agent on behalf of actor, a human agent manager. The
// bootstrap agents are controlled by environment configuration and cannot be
// revoked here.
func (s *AgentService) Revoke(ctx context.Context, actor *domain.Agent, id string) error {
	if !canManageAgents(actor) {
		return ErrAgentAdminForbidden
	}
	if reservedName(id) {
		return fmt.Errorf("%w: bootstrap agents are controlled by KBASE_AGENT_TOKEN / KBASE_HUMAN_TOKEN and cannot be revoked here", ErrInvalidAgent)
	}
	return s.inTx(ctx, func(ctx context.Context) error {
		ok, err := s.repo.SetStatus(ctx, id, domain.AgentRevoked)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: %q", ErrAgentNotFound, id)
		}
		return s.publish(ctx, domain.EventAgentRevoked, actor.ID, id, map[string]any{})
	})
}
