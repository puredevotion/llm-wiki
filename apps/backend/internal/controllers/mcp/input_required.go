package mcp

import (
	"context"
	"encoding/json"

	"github.com/google/jsonschema-go/jsonschema"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Multi round-trip requests (SEP-2322, spec 2026-07-28): instead of calling
// the client mid-request, a server answers tools/call with an input-required
// result; the client fulfils the inputRequests (for example an elicitation)
// and retries the same call with inputResponses and the echoed requestState.
// The go-sdk client does the retry loop itself. For pre-2026 clients the SDK
// server middleware falls back to server-initiated elicitation, which a
// stateless HTTP server cannot do, so such calls fail with an error there.
//
// InputGate is the extension point for a policy "approve" tier: it runs
// before a tool and may demand input. No approval queue lives here.

// ToolCall is what a gate sees: the tool, its raw arguments, and, on a retry,
// the client's answers and the state the gate returned earlier.
type ToolCall struct {
	Name      string
	Arguments json.RawMessage
	Responses mcpsdk.InputResponseMap
	State     string
}

// InputRequirement asks the client for input before the tool may run. State is
// opaque and echoed back on the retry; encode anything needed to correlate the
// retry (never secrets, the client can read and replay it).
type InputRequirement struct {
	Requests mcpsdk.InputRequestMap
	State    string
}

// InputGate decides whether a tool call may proceed. Return (nil, nil) to
// allow, a requirement to ask for input, or an error to deny the call.
type InputGate interface {
	Check(ctx context.Context, call ToolCall) (*InputRequirement, error)
}

// installInputGate wires gate in front of every tools/call. A nil gate is a no-op.
func installInputGate(server *mcpsdk.Server, gate InputGate) {
	if gate == nil {
		return
	}
	server.AddReceivingMiddleware(func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			call, ok := req.(*mcpsdk.CallToolRequest)
			if method != "tools/call" || !ok || call.Params == nil {
				return next(ctx, method, req)
			}
			need, err := gate.Check(ctx, ToolCall{
				Name:      call.Params.Name,
				Arguments: call.Params.Arguments,
				Responses: call.Params.InputResponses,
				State:     call.Params.RequestState,
			})
			if err != nil {
				return nil, err
			}
			if need != nil {
				return &mcpsdk.CallToolResult{InputRequests: need.Requests, RequestState: need.State}, nil
			}
			return next(ctx, method, req)
		}
	})
}

// ApprovalRequest builds an elicitation asking the user to approve an action,
// keyed so the answer can be read back with Approved.
func ApprovalRequest(message, key string) mcpsdk.InputRequestMap {
	return mcpsdk.InputRequestMap{key: &mcpsdk.ElicitParams{
		Message: message,
		RequestedSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"approve": {Type: "boolean", Description: "true to approve the action"},
			},
			Required: []string{"approve"},
		},
	}}
}

// Approved reports whether the client accepted the elicitation under key with
// approve=true.
func Approved(responses mcpsdk.InputResponseMap, key string) bool {
	res, ok := responses[key].(*mcpsdk.ElicitResult)
	if !ok || res.Action != "accept" {
		return false
	}
	v, _ := res.Content["approve"].(bool)
	return v
}
