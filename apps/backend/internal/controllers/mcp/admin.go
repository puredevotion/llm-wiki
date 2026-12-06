package mcp

import (
	"context"
	"encoding/json"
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

type AuditLogInput struct {
	AgentID string `json:"agent_id,omitempty" jsonschema:"optional filter: only entries for this agent ID"`
	Limit   int    `json:"limit,omitempty" jsonschema:"maximum entries to return, newest first, default 50, maximum 500"`
}

type AuditLogOutput struct {
	Entries []*domain.AuditEntry `json:"entries"`
}

func registerAdminTools(server *mcpsdk.Server, g *Gate) {
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.list_approvals",
		Description: "List tool calls parked for approval (read-only; needs the admin.approvals:read grant). Optional status filter and limit. Approvals are decided by a human over REST, never through MCP.",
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
		Name:        "kb.audit_log",
		Description: "Read the append-only audit log of tool calls, newest first (read-only; needs the admin.audit:read grant).",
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

}
