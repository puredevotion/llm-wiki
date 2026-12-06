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

// AgentKind separates LLM/automation principals from human ones. Only a
// human principal may decide approvals or manage agents.
type AgentKind string

const (
	AgentMachine AgentKind = "machine"
	AgentHuman   AgentKind = "human"
)

// Valid reports whether k is a known kind.
func (k AgentKind) Valid() bool { return k == AgentMachine || k == AgentHuman }

// Agent is a named principal (machine or human). TokenHash is the hex sha256
// of its bearer token; the token itself is never stored. CreatedBy is the id
// of the principal that created it (empty for bootstrap agents).
type Agent struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Kind      AgentKind   `json:"kind"`
	TokenHash string      `json:"-"`
	Status    AgentStatus `json:"status"`
	CreatedBy string      `json:"created_by,omitempty"`
	CreatedAt time.Time   `json:"created_at"`
	Grants    []Grant     `json:"grants"`
}

// IsHuman reports whether a is a human principal. A nil agent is not.
func (a *Agent) IsHuman() bool { return a != nil && a.Kind == AgentHuman }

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
	ArgsHash     string          `json:"args_hash"` // sha256 of the canonical args; verified before execution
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
	DecidedBy    string    `json:"decided_by,omitempty"` // approval decisions: human id, or "system" for expiry
	CreatedAt    time.Time `json:"created_at"`
}
