package services

import "context"

// CallInfo identifies the tool call a service is running on behalf of. The
// MCP gate attaches it to the request context so services can attribute the
// facts they record (domain events) to the calling agent and request.
type CallInfo struct {
	AgentID   string
	RequestID string
}

type callInfoKey struct{}

// WithCall returns ctx carrying info.
func WithCall(ctx context.Context, info CallInfo) context.Context {
	return context.WithValue(ctx, callInfoKey{}, info)
}

// CallFrom returns the CallInfo carried by ctx, if any.
func CallFrom(ctx context.Context) (CallInfo, bool) {
	info, ok := ctx.Value(callInfoKey{}).(CallInfo)
	return info, ok
}
