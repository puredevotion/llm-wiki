// Package policy is the pure policy engine: given an agent, a capability and
// call arguments it decides allow, approve or deny. It performs no I/O.
//
// Capability naming: "<connector>.<action>[:<class>]", lowercase, for example
// kb.search:read, kb.ingest:write, gmail.send, whatsapp.send,
// ha.service_call, ha.config_write. Grants are glob patterns over these names
// ("kb.*", "*:read", "gmail.send"). Resolution rules:
//
//  1. a nil or non-active agent is denied;
//  2. no matching grant means deny (default deny);
//  3. among matching grants the strictest wins: deny > approve > allow.
package policy

import (
	"fmt"
	"path"
	"regexp"

	"llm-wiki/apps/backend/internal/domain"
)

// Capabilities that guard the gateway's own admin surface.
const (
	CapApprovalsRead   = "kb.approvals:read"
	CapApprovalsDecide = "kb.approvals:decide"
	CapAuditRead       = "kb.audit:read"
	CapAgentsAdmin     = "kb.agents:admin"
)

type Effect int

const (
	Deny Effect = iota
	Approve
	Allow
)

func (e Effect) String() string {
	switch e {
	case Allow:
		return "allow"
	case Approve:
		return "approve"
	default:
		return "deny"
	}
}

// Decision is the outcome of an evaluation.
type Decision struct {
	Effect Effect
	Reason string
}

// Evaluate decides whether agent may use capability. args is accepted so
// future rules can constrain by argument (for example an allowlisted
// recipient); grants do not inspect it yet.
func Evaluate(agent *domain.Agent, capability string, args map[string]any) Decision {
	if agent == nil {
		return Decision{Deny, "no authenticated agent"}
	}
	if agent.Status != domain.AgentActive {
		return Decision{Deny, fmt.Sprintf("agent %q is not active", agent.Name)}
	}
	if capability == "" {
		return Decision{Deny, "empty capability"}
	}
	var allowBy, approveBy, denyBy string
	for _, g := range agent.Grants {
		if !g.Tier.Valid() {
			continue
		}
		ok, err := path.Match(g.Pattern, capability)
		if err != nil || !ok {
			continue
		}
		switch g.Tier {
		case domain.TierDeny:
			if denyBy == "" {
				denyBy = g.Pattern
			}
		case domain.TierApprove:
			if approveBy == "" {
				approveBy = g.Pattern
			}
		case domain.TierAllow:
			if allowBy == "" {
				allowBy = g.Pattern
			}
		}
	}
	switch {
	case denyBy != "":
		return Decision{Deny, fmt.Sprintf("capability %s denied by grant %q", capability, denyBy)}
	case approveBy != "":
		return Decision{Approve, fmt.Sprintf("capability %s requires approval (grant %q)", capability, approveBy)}
	case allowBy != "":
		return Decision{Allow, fmt.Sprintf("capability %s allowed by grant %q", capability, allowBy)}
	}
	return Decision{Deny, fmt.Sprintf("no grant covers capability %s (default deny)", capability)}
}

var patternChars = regexp.MustCompile(`^[a-z0-9_.:*?-]+$`)

// ValidatePattern checks a grant pattern is a well-formed glob over
// capability names.
func ValidatePattern(p string) error {
	if !patternChars.MatchString(p) {
		return fmt.Errorf("invalid grant pattern %q: use lowercase letters, digits and _ . : - with * wildcards", p)
	}
	if _, err := path.Match(p, ""); err != nil {
		return fmt.Errorf("invalid grant pattern %q: %w", p, err)
	}
	return nil
}

// ValidateGrants checks every grant's pattern and tier.
func ValidateGrants(grants []domain.Grant) error {
	for _, g := range grants {
		if err := ValidatePattern(g.Pattern); err != nil {
			return err
		}
		if !g.Tier.Valid() {
			return fmt.Errorf("invalid tier %q for %q: want allow, approve or deny", g.Tier, g.Pattern)
		}
	}
	return nil
}
