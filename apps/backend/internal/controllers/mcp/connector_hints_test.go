package mcp

import (
	"context"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
)

// Connector tools reach the outside world (openWorldHint). Calendar update and delete change or
// remove existing items there (destructiveHint); sending mail or messages only adds, which the
// spec counts as non-destructive. Their MCP hints must say so, since clients use them to decide what to
// confirm with the user.
func TestConnectorToolHints(t *testing.T) {
	ws := newWsEnv(t, okCreds)
	tools := map[string]*mcpsdk.Tool{}
	collect := func(cs *mcpsdk.ClientSession) {
		res, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range res.Tools {
			tools[tl.Name] = tl
		}
	}
	collect(ws.agent(t, "r", allow("gmail.read")...))
	wa := newWAEnv(t)
	collect((&gateEnv{url: wa.url}).connect(t, "boot-token"))
	sig := newSignalEnv(t, []domain.Grant{{Pattern: "signal.read", Tier: domain.TierAllow}})
	collect(sig.connect(t, sig.agent))
	for name, destructive := range map[string]bool{"kb.mail": false, "kb.calendar": true, "kb.whatsapp": false, "kb.signal": false} {
		tl := tools[name]
		if tl == nil || tl.Annotations == nil {
			t.Fatalf("%s missing", name)
		}
		a := tl.Annotations
		if a.OpenWorldHint == nil || !*a.OpenWorldHint {
			t.Errorf("%s: openWorldHint must be true", name)
		}
		if a.DestructiveHint == nil || *a.DestructiveHint != destructive {
			t.Errorf("%s: destructiveHint = %v, want %v", name, a.DestructiveHint, destructive)
		}
		if a.ReadOnlyHint {
			t.Errorf("%s: not read-only", name)
		}
	}
	if d := tools["kb.whatsapp"].Description; strings.Contains(d, "unless") || !strings.Contains(d, "always queued for human approval") {
		t.Errorf("kb.whatsapp description: %s", d)
	}
	for _, name := range []string{"kb.mail", "kb.calendar", "kb.signal", "kb.whatsapp"} {
		if !strings.Contains(serverInstructions, name) {
			t.Errorf("serverInstructions must mention %s", name)
		}
	}
}
