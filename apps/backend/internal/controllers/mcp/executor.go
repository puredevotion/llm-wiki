package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

const executionTimeout = 60 * time.Second

// newExecutor runs approved calls against an ungated server instance over an
// in-memory transport. The policy check already happened when the call was
// parked and when it was approved, so the internal server is trusted; the
// server's own token is added for tools whose schema still accepts one.
func newExecutor(factory func(*http.Request) *mcpsdk.Server, serverToken string) services.Executor {
	return func(ctx context.Context, a *domain.Approval) string {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), executionTimeout)
		defer cancel()

		var args map[string]any
		if err := json.Unmarshal(a.Args, &args); err != nil || args == nil {
			args = map[string]any{}
		}

		ct, st := mcpsdk.NewInMemoryTransports()
		// The call context does not cross the in-memory transport: inject it
		// so services attribute the approved call to its requester.
		srv := factory(nil)
		if info, ok := services.CallFrom(ctx); ok {
			srv.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
				return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
					return next(services.WithCall(ctx, info), method, req)
				}
			})
		}
		ss, err := srv.Connect(ctx, st, nil)
		if err != nil {
			return "error"
		}
		defer ss.Close()
		cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "approval-executor", Version: "1"}, nil).Connect(ctx, ct, nil)
		if err != nil {
			return "error"
		}
		defer cs.Close()

		if acceptsToken(ctx, cs, a.Tool) {
			args["token"] = serverToken
		}
		res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{Name: a.Tool, Arguments: args})
		if err != nil {
			return "error"
		}
		if res.IsError {
			if (a.Tool == "kb.whatsapp" || a.Tool == "kb.signal") && rateLimited(res) {
				return services.ResultRateLimited
			}
			return "error"
		}
		return "ok"
	}
}

func acceptsToken(ctx context.Context, cs *mcpsdk.ClientSession, tool string) bool {
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		return false
	}
	for _, t := range tools.Tools {
		if t.Name != tool {
			continue
		}
		raw, _ := json.Marshal(t.InputSchema)
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		_ = json.Unmarshal(raw, &schema)
		_, ok := schema.Properties["token"]
		return ok
	}
	return false
}

// sendRateLimitText is part of every send rate-limit error the outbound tools
// return (kb.whatsapp, kb.signal); such a call was refused before anything ran.
const sendRateLimitText = "send rate limit reached"

func rateLimited(res *mcpsdk.CallToolResult) bool {
	for _, c := range res.Content {
		if t, ok := c.(*mcpsdk.TextContent); ok && strings.Contains(t.Text, sendRateLimitText) {
			return true
		}
	}
	return false
}
