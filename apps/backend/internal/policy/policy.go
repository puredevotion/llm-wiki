// Package policy is the pure policy engine: given an agent, a capability and
// call arguments it decides allow, approve or deny. It performs no I/O.
//
// Capability naming: "<connector>.<action>[:<class>]", lowercase, for example
// kb.search:read, kb.ingest:write, gmail.send, whatsapp.send,
// ha.service_call, ha.config_write. Grants are glob patterns over these names
// ("kb.*", "*:read", "gmail.send"). Resolution rules:
//
//  0. capabilities in the admin. namespace (admin.approvals:read, ...) are
//     only matched by an exact grant; no wildcard ever reaches them;
//  1. a nil or non-active agent is denied;
//  2. no matching grant means deny (default deny);
//  3. among matching grants the strictest wins: deny > approve > allow.
package policy

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"llm-wiki/apps/backend/internal/domain"
)

// AdminNamespace prefixes the capabilities that guard the gateway's own
// admin surface. No wildcard pattern ever matches a capability in it.
const AdminNamespace = "admin."

// Capabilities that guard the gateway's own admin surface.
const (
	CapApprovalsRead    = "admin.approvals:read"
	CapApprovalsDecide  = "admin.approvals:decide"
	CapAuditRead        = "admin.audit:read"
	CapAgentsManage     = "admin.agents:manage"
	CapActivityRead     = "admin.activity:read"
	CapConnectorsManage = "admin.connectors:manage"
)

// Workspace connector capabilities (kb.mail, kb.calendar).
const (
	CapGmailRead       = "gmail.read"
	CapGmailDraft      = "gmail.draft"
	CapGmailSend       = "gmail.send"
	CapCalendarRead    = "calendar.read"
	CapCalendarWrite   = "calendar.write"
	CapCalendarDelete  = "calendar.delete"
	actionCalendarEdit = "update"
)

// Outbound messaging capabilities (kb.signal, kb.whatsapp).
const (
	CapSignalSend   = "signal.send"
	CapWhatsAppSend = "whatsapp.send"
)

// WorkspaceCapability maps a kb.mail / kb.calendar action to its capability.
// Unknown actions map to a name only a "*" grant can reach.
func WorkspaceCapability(tool, action string) string {
	switch tool + "/" + action {
	case "kb.mail/search", "kb.mail/get":
		return CapGmailRead
	case "kb.mail/draft":
		return CapGmailDraft
	case "kb.mail/send":
		return CapGmailSend
	case "kb.calendar/list":
		return CapCalendarRead
	case "kb.calendar/create", "kb.calendar/update":
		return CapCalendarWrite
	case "kb.calendar/delete":
		return CapCalendarDelete
	}
	// The action is agent-controlled and unbounded: it never becomes part of the name.
	return "unmapped." + tool
}

// Floor lifts an allow decision to approve for the actions that act on the
// real world (see approvalFloor). The gate applies it after Evaluate; Evaluate
// itself stays grant-only so delegation checks are unaffected.
//
// One narrow opt-out exists: an agent holding an exact-name allow grant for
// signal.send or whatsapp.send (not a wildcard) sends without parking. The
// owner creates such an agent on purpose, so that a message the owner asks for
// in chat needs no second approval. Evaluate has already applied deny and
// approve grants by then, so a stricter grant still wins.
func Floor(d Decision, agent *domain.Agent, capability string, args map[string]any) Decision {
	if d.Effect == Allow && approvalFloor(capability, args) && !sendOptIn(agent, capability) {
		return Decision{Approve, fmt.Sprintf("capability %s requires approval (built-in floor)", capability)}
	}
	return d
}

// sendOptIn reports whether agent is an active, non-human agent with an exact
// allow grant for a messaging send capability. Wildcards never opt out, and
// neither do the mail and calendar floors.
func sendOptIn(agent *domain.Agent, capability string) bool {
	if capability != CapSignalSend && capability != CapWhatsAppSend {
		return false
	}
	if agent == nil || agent.IsHuman() || agent.Status != domain.AgentActive {
		return false
	}
	for _, g := range agent.Grants {
		if g.Pattern == capability && g.Tier == domain.TierAllow {
			return true
		}
	}
	return false
}

// approvalFloor lists the actions on the real world that are not run without
// a human by default, whatever the grant tier: sending mail, Signal or
// WhatsApp messages, deleting events and editing existing events. A grant
// tiered allow is lifted to approve, except for the exact-grant opt-out of
// Signal and WhatsApp sends (see Floor).
func approvalFloor(capability string, args map[string]any) bool {
	switch capability {
	case CapGmailSend, CapCalendarDelete, CapSignalSend, CapWhatsAppSend:
		return true
	case CapCalendarWrite:
		a, _ := args["action"].(string)
		return a == actionCalendarEdit
	}
	return false
}

// AdminCapabilities lists every admin capability.
func AdminCapabilities() []string {
	return []string{CapApprovalsRead, CapApprovalsDecide, CapAuditRead, CapAgentsManage, CapActivityRead, CapConnectorsManage}
}

// IsAdminCapability reports whether c is in the admin namespace.
func IsAdminCapability(c string) bool { return strings.HasPrefix(c, AdminNamespace) }

// Connector read capabilities, which predate the ":read" class naming.
const (
	CapSignalRead   = "signal.read"
	CapWhatsAppRead = "whatsapp.read"
)

// IsReadCapability reports whether c only reads: the ":read" class or one of the connector
// reads (gmail.read, calendar.read, signal.read, whatsapp.read).
func IsReadCapability(c string) bool {
	switch c {
	case CapGmailRead, CapCalendarRead, CapSignalRead, CapWhatsAppRead:
		return true
	}
	return strings.HasSuffix(c, ":read")
}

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
		if !matches(g.Pattern, capability) {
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

func hasWildcard(p string) bool { return strings.ContainsAny(p, "*?[\\") }

// matches applies a grant pattern to a capability. Admin capabilities only
// match an exact, wildcard-free grant, so "*", "kb.*" or "*:read" can never
// hand out admin rights.
func matches(pattern, capability string) bool {
	if IsAdminCapability(capability) {
		return !hasWildcard(pattern) && pattern == capability
	}
	ok, err := path.Match(pattern, capability)
	return err == nil && ok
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
	if IsAdminCapability(p) && hasWildcard(p) {
		return fmt.Errorf("invalid grant pattern %q: admin capabilities are granted by exact name only", p)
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
