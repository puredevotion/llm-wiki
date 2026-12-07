package mcp

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"llm-wiki/apps/backend/internal/clients/gcalendar"
	"llm-wiki/apps/backend/internal/clients/mail"
)

// Header-like fields come from outside too: they are capped like the body, so a sender cannot
// put a huge instruction-laden subject or event title into the agent context.
func TestUntrustedHeaderFieldsAreCapped(t *testing.T) {
	long := strings.Repeat("x", 100000)
	e := newWsEnv(t, okCreds)
	e.mail.hits = []mail.Summary{{UID: 1, From: long, Subject: long, Date: time.Unix(0, 0)}}
	e.mail.header = long
	e.cal.events = []gcalendar.Event{{ID: "ev1", Summary: long, Location: long}}
	cs := e.agent(t, "reader", allow("gmail.read", "calendar.read")...)

	short := func(field string, v any) {
		t.Helper()
		s, _ := v.(string)
		if n := utf8.RuneCountInString(s); n == 0 || n > maxHeaderChars+len("[truncated]")+1 {
			t.Errorf("%s: %d runes", field, n)
		}
		if !strings.HasSuffix(s, "[truncated]") {
			t.Errorf("%s: truncation not marked", field)
		}
	}
	out := structured(t, call(t, cs, "kb.mail", map[string]any{"action": "search"}))
	hit := out["hits"].([]any)[0].(map[string]any)
	short("hit.from", hit["from"])
	short("hit.subject", hit["subject"])
	msg := structured(t, call(t, cs, "kb.mail", map[string]any{"action": "get", "uid": 1}))["message"].(map[string]any)
	for _, f := range []string{"from", "to", "cc", "subject", "message_id"} {
		short("message."+f, msg[f])
	}
	ev := structured(t, call(t, cs, "kb.calendar", map[string]any{"action": "list"}))["events"].([]any)[0].(map[string]any)
	short("event.summary", ev["summary"])
	short("event.location", ev["location"])
}
