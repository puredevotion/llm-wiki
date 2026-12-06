package domain

import (
	"encoding/json"
	"time"
)

// Tier is the autonomy level a grant gives an agent for a capability.
type Tier string

const (
	TierAllow   Tier = "allow"
	TierApprove Tier = "approve"
	TierDeny    Tier = "deny"
)

// Valid reports whether t is a known tier.
func (t Tier) Valid() bool {
	return t == TierAllow || t == TierApprove || t == TierDeny
}

// Grant gives an agent a tier for every capability matching Pattern. Patterns
// are glob expressions over capability names, for example "kb.search:read",
// "kb.*", "*:read" or "gmail.send".
type Grant struct {
	Pattern string `json:"pattern" jsonschema:"glob over capability names, for example kb.search:read, kb.* or gmail.send"`
	Tier    Tier   `json:"tier" jsonschema:"allow, approve or deny"`
}

type AgentStatus string

const (
	AgentActive  AgentStatus = "active"
	AgentRevoked AgentStatus = "revoked"
)

// Agent is a named machine identity. TokenHash is the hex sha256 of its bearer
// token; the token itself is never stored.
type Agent struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	TokenHash string      `json:"-"`
	Status    AgentStatus `json:"status"`
	CreatedAt time.Time   `json:"created_at"`
	Grants    []Grant     `json:"grants"`
}

type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalDenied   ApprovalStatus = "denied"
	ApprovalExpired  ApprovalStatus = "expired"
)

// Approval is a tool call parked until a human or admin agent decides it.
type Approval struct {
	ID           string          `json:"id"`
	AgentID      string          `json:"agent_id"`
	Tool         string          `json:"tool"`
	Capability   string          `json:"capability"`
	Args         json.RawMessage `json:"args"`
	Status       ApprovalStatus  `json:"status"`
	CreatedAt    time.Time       `json:"created_at"`
	ExpiresAt    time.Time       `json:"expires_at"`
	DecidedBy    string          `json:"decided_by,omitempty"`
	DecidedAt    *time.Time      `json:"decided_at,omitempty"`
	ResultStatus string          `json:"result_status,omitempty"`
}

// AuditEntry is one append-only record per tool call.
type AuditEntry struct {
	ID           string    `json:"id"`
	AgentID      string    `json:"agent_id"`
	Tool         string    `json:"tool"`
	Capability   string    `json:"capability"`
	Decision     string    `json:"decision"`
	ArgsHash     string    `json:"args_hash"`
	ArgsSummary  string    `json:"args_summary"`
	ResultStatus string    `json:"result_status"`
	RequestID    string    `json:"request_id"`
	ApprovalID   string    `json:"approval_id,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}
