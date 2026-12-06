package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

// WithActivity registers the read-only kb.activity tool.
func WithActivity(svc *services.ActivityService) Option { return func(o *options) { o.activity = svc } }

type ActivityInput struct {
	Entity string `json:"entity,omitempty" jsonschema:"optional id of a zettel, topic, project, person or actor: only activity on or connected to it"`
	Actor  string `json:"actor,omitempty" jsonschema:"optional id of the agent or person who acted"`
	From   string `json:"from,omitempty" jsonschema:"optional RFC3339 lower bound of the time range"`
	To     string `json:"to,omitempty" jsonschema:"optional RFC3339 upper bound of the time range"`
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum activities, newest first, default 50, maximum 500"`
}

type ActivityOutput struct {
	Activities []*domain.Activity `json:"activities"`
}

func normalizeActivityInput(in ActivityInput) (domain.EventFilter, error) {
	f := domain.EventFilter{Entity: in.Entity, ActorID: in.Actor, Limit: in.Limit}
	if in.Limit < 0 {
		return f, fmt.Errorf("limit must be non-negative")
	}
	for _, p := range []struct {
		name, v string
		dst     **time.Time
	}{{"from", in.From, &f.From}, {"to", in.To, &f.To}} {
		if p.v == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, p.v)
		if err != nil {
			return f, fmt.Errorf("%s must be an RFC3339 timestamp", p.name)
		}
		*p.dst = &t
	}
	if f.From != nil && f.To != nil && f.To.Before(*f.From) {
		return f, fmt.Errorf("to must not be before from")
	}
	return f, nil
}

func registerActivityTool(server *mcpsdk.Server, logger *slog.Logger, svc *services.ActivityService) {
	if svc == nil {
		return
	}
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.activity",
		Annotations: toolAnnotations("Who did what, when", true),
		Description: "Read-only. Answers who did what, when and connected to whom: agent tool calls, approvals and what they changed, newest first. Filter by entity (zettel, topic, project, person or actor id), actor, and an RFC3339 from/to range.",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ActivityInput) (*mcpsdk.CallToolResult, ActivityOutput, error) {
		f, err := normalizeActivityInput(in)
		if err != nil {
			return nil, ActivityOutput{}, err
		}
		out, err := svc.List(ctx, f)
		if err != nil {
			logger.ErrorContext(ctx, "activity query failed", "error", err)
			return nil, ActivityOutput{}, fmt.Errorf("activity query failed")
		}
		return nil, ActivityOutput{Activities: out}, nil
	})
}
