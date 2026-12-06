package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
)

type ListApprovalsInput struct {
	Status string `json:"status,omitempty" jsonschema:"optional filter: pending, approved, denied or expired; all statuses when omitted"`
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum approvals to return, default 50, maximum 500"`
}

// ApprovalView is the MCP-facing shape of a parked call (args as an object).
type ApprovalView struct {
	ID           string         `json:"id"`
	AgentID      string         `json:"agent_id"`
	Tool         string         `json:"tool"`
	Capability   string         `json:"capability"`
	Args         map[string]any `json:"args"`
	Status       string         `json:"status"`
	CreatedAt    time.Time      `json:"created_at"`
	ExpiresAt    time.Time      `json:"expires_at"`
	DecidedBy    string         `json:"decided_by,omitempty"`
	DecidedAt    *time.Time     `json:"decided_at,omitempty"`
	ResultStatus string         `json:"result_status,omitempty"`
}

func approvalView(a *domain.Approval) *ApprovalView {
	var args map[string]any
	_ = json.Unmarshal(a.Args, &args)
	return &ApprovalView{ID: a.ID, AgentID: a.AgentID, Tool: a.Tool, Capability: a.Capability, Args: args, Status: string(a.Status),
		CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, DecidedBy: a.DecidedBy, DecidedAt: a.DecidedAt, ResultStatus: a.ResultStatus}
}

type ListApprovalsOutput struct {
	Approvals []*ApprovalView `json:"approvals"`
}

type DecideApprovalInput struct {
	ApprovalID string `json:"approval_id" jsonschema:"ID of the pending approval, from the pending_approval result or kb.list_approvals"`
	Decision   string `json:"decision" jsonschema:"approve or deny; approve runs the parked call exactly once"`
}

type DecideApprovalOutput struct {
	Approval *ApprovalView `json:"approval"`
}

type AuditLogInput struct {
	AgentID string `json:"agent_id,omitempty" jsonschema:"optional filter: only entries for this agent ID"`
	Limit   int    `json:"limit,omitempty" jsonschema:"maximum entries to return, newest first, default 50, maximum 500"`
}

type AuditLogOutput struct {
	Entries []*domain.AuditEntry `json:"entries"`
}

type ManageAgentsInput struct {
	Action  string         `json:"action" jsonschema:"create, list or revoke"`
	Name    string         `json:"name,omitempty" jsonschema:"create only: unique agent name"`
	Grants  []domain.Grant `json:"grants,omitempty" jsonschema:"create only: capability grants, each {pattern, tier}; pattern is a glob such as kb.search:read or kb.*, tier is allow, approve or deny. No grants means the agent can do nothing."`
	AgentID string         `json:"agent_id,omitempty" jsonschema:"revoke only: ID of the agent to revoke"`
}

type ManageAgentsOutput struct {
	Agent  *domain.Agent   `json:"agent,omitempty"`
	Agents []*domain.Agent `json:"agents,omitempty"`
	Token  string          `json:"token,omitempty" jsonschema:"create only: the new agent's bearer token; shown once and never stored"`
	Status string          `json:"status"`
}

func registerAdminTools(server *mcpsdk.Server, g *Gate) {
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.list_approvals",
		Description: "List tool calls parked for approval (admin only). Optional status filter and limit.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ListApprovalsInput) (*mcpsdk.CallToolResult, ListApprovalsOutput, error) {
		list, err := g.Gateway.ListApprovals(ctx, domain.ApprovalStatus(in.Status), in.Limit)
		if err != nil {
			return nil, ListApprovalsOutput{}, err
		}
		views := make([]*ApprovalView, 0, len(list))
		for _, a := range list {
			views = append(views, approvalView(a))
		}
		return nil, ListApprovalsOutput{Approvals: views}, nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.decide_approval",
		Description: "Approve or deny a pending approval (admin only). Approving runs the parked call exactly once. An agent cannot decide its own request.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in DecideApprovalInput) (*mcpsdk.CallToolResult, DecideApprovalOutput, error) {
		if in.Decision != "approve" && in.Decision != "deny" {
			return nil, DecideApprovalOutput{}, errors.New("decision must be approve or deny")
		}
		if in.ApprovalID == "" {
			return nil, DecideApprovalOutput{}, errors.New("approval_id is required")
		}
		a, err := g.Gateway.Decide(ctx, agentFrom(ctx), in.ApprovalID, in.Decision == "approve")
		if err != nil {
			return nil, DecideApprovalOutput{}, err
		}
		return nil, DecideApprovalOutput{Approval: approvalView(a)}, nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.audit_log",
		Description: "Read the append-only audit log of tool calls (admin only), newest first.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in AuditLogInput) (*mcpsdk.CallToolResult, AuditLogOutput, error) {
		entries, err := g.Gateway.ListAudit(ctx, in.AgentID, in.Limit)
		if err != nil {
			return nil, AuditLogOutput{}, err
		}
		if entries == nil {
			entries = []*domain.AuditEntry{}
		}
		return nil, AuditLogOutput{Entries: entries}, nil
	})

	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.manage_agents",
		Description: "Create, list and revoke named agents and their capability grants (admin only). Actions: create (needs name, grants; returns the bearer token once), list, revoke (needs agent_id).",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ManageAgentsInput) (*mcpsdk.CallToolResult, ManageAgentsOutput, error) {
		switch in.Action {
		case "create":
			a, token, err := g.Agents.Create(ctx, in.Name, in.Grants)
			if err != nil {
				return nil, ManageAgentsOutput{}, err
			}
			return nil, ManageAgentsOutput{Agent: a, Token: token, Status: "agent_created"}, nil
		case "list":
			list, err := g.Agents.List(ctx)
			if err != nil {
				return nil, ManageAgentsOutput{}, err
			}
			return nil, ManageAgentsOutput{Agents: list, Status: "success"}, nil
		case "revoke":
			if in.AgentID == "" {
				return nil, ManageAgentsOutput{}, errors.New("agent_id is required")
			}
			if err := g.Agents.Revoke(ctx, in.AgentID); err != nil {
				return nil, ManageAgentsOutput{}, err
			}
			return nil, ManageAgentsOutput{Status: "agent_revoked"}, nil
		}
		return nil, ManageAgentsOutput{}, fmt.Errorf("unsupported action: %s", in.Action)
	})
}
