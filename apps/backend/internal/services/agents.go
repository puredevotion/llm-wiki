package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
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

// humanAgent holds the admin namespace only, by exact name.
func (s *AgentService) humanAgent() *domain.Agent {
	var grants []domain.Grant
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
	agents, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	var found *domain.Agent
	for _, a := range agents {
		if subtle.ConstantTimeCompare(h, []byte(a.TokenHash)) == 1 {
			found = a
		}
	}
	if found == nil || found.Status != domain.AgentActive {
		return nil, nil
	}
	return found, nil
}

// Create registers a new agent and returns its token. The token is shown
// once; only its hash is stored.
func (s *AgentService) Create(ctx context.Context, name string, grants []domain.Grant) (*domain.Agent, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", errors.New("name is required")
	}
	if reservedName(name) {
		return nil, "", fmt.Errorf("name %q is reserved", name)
	}
	if err := policy.ValidateGrants(grants); err != nil {
		return nil, "", err
	}
	token := "kb_" + base64.RawURLEncoding.EncodeToString(mustRandom(32))
	a := &domain.Agent{ID: randomHex(8), Name: name, Kind: domain.AgentMachine, TokenHash: HashToken(token), Status: domain.AgentActive, CreatedAt: s.now().UTC(), Grants: grants}
	if err := s.repo.Save(ctx, a); err != nil {
		return nil, "", err
	}
	return a, token, nil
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

// Revoke disables an agent. The bootstrap agent is controlled by environment
// configuration and cannot be revoked here.
func (s *AgentService) Revoke(ctx context.Context, id string) error {
	if reservedName(id) {
		return errors.New("bootstrap agents are controlled by KBASE_AGENT_TOKEN / KBASE_HUMAN_TOKEN and cannot be revoked here")
	}
	ok, err := s.repo.SetStatus(ctx, id, domain.AgentRevoked)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("agent %q not found", id)
	}
	return nil
}
