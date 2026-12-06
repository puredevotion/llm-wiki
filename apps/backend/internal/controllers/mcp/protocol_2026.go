package mcp

import (
	"context"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Protocol revisions served. 2026-07-28 is stateless (no initialize, no
// Mcp-Session-Id); the 2025 revisions remain for clients such as Claude Code
// that still send initialize. Older revisions are deliberately not advertised.
const (
	protocolVersion2026 = "2026-07-28"
	protocolVersion2025 = "2025-11-25"
	protocolVersion2506 = "2025-06-18"
)

// listCacheTTLMs is how long clients may cache server/discover and tools/list.
// The tool set only changes on deploy, so five minutes is safe.
const listCacheTTLMs = 5 * 60 * 1000

// streamableOptions runs Streamable HTTP without sessions: we serve a single
// replica behind a proxy, and sessionless handling is restart-safe and is the
// only mode in which go-sdk accepts protocol 2026-07-28. Legacy initialize
// clients are still served (each request gets a temporary session).
func streamableOptions() *mcpsdk.StreamableHTTPOptions {
	return &mcpsdk.StreamableHTTPOptions{Stateless: true}
}

// serverOptions builds the per-server options: instructions, the protocol
// versions we advertise, and cache hints for discover/list results. The
// endpoint is bearer-authenticated, so cached results are private.
func serverOptions(instructions string) *mcpsdk.ServerOptions {
	return &mcpsdk.ServerOptions{
		Instructions:              instructions,
		SupportedProtocolVersions: []string{protocolVersion2026, protocolVersion2025, protocolVersion2506},
		SetCacheable: func(_ context.Context, _ mcpsdk.Request, c *mcpsdk.Cacheable) {
			c.TTLMs = listCacheTTLMs
			c.CacheScope = "private"
		},
	}
}

// toolAnnotations returns explicit hints for a kb tool. The spec defaults
// destructiveHint and openWorldHint to true, so both are always set. kb tools
// only add data (never delete) and talk only to the local knowledge base.
func toolAnnotations(title string, readOnly bool) *mcpsdk.ToolAnnotations {
	no := false
	return &mcpsdk.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    readOnly,
		DestructiveHint: &no,
		IdempotentHint:  readOnly,
		OpenWorldHint:   &no,
	}
}
