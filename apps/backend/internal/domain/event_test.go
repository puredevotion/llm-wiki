package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDomainEventPayloadAccessors(t *testing.T) {
	e := &DomainEvent{Payload: json.RawMessage(`{"tool":"kb.search","n":3,"ids":["a","b"]}`)}
	if e.PayloadString("tool") != "kb.search" || e.PayloadString("n") != "" || e.PayloadString("missing") != "" {
		t.Fatal("PayloadString")
	}
	if got := e.PayloadStrings("ids"); len(got) != 2 || got[1] != "b" {
		t.Fatalf("PayloadStrings: %v", got)
	}
	if e.PayloadStrings("tool") != nil || e.PayloadStrings("missing") != nil {
		t.Fatal("non-array and missing keys yield nil")
	}
	bad := &DomainEvent{Payload: json.RawMessage(`not json`)}
	if bad.PayloadString("x") != "" || bad.PayloadStrings("x") != nil {
		t.Fatal("invalid payload yields zero values")
	}
}

func TestDomainEventSummary(t *testing.T) {
	cases := []struct {
		e    DomainEvent
		want string
	}{
		{DomainEvent{Type: EventAgentToolCalled, Payload: json.RawMessage(`{"tool":"kb.search","decision":"allow","result":"ok"}`)}, "Ann called kb.search (allow, ok)"},
		{DomainEvent{Type: EventApprovalRequested, Payload: json.RawMessage(`{"tool":"t"}`)}, "Ann requested approval to call t"},
		{DomainEvent{Type: EventApprovalDecided, Payload: json.RawMessage(`{"tool":"t","decision":"denied"}`)}, "Ann denied the request to call t"},
		{DomainEvent{Type: EventApprovalExecuted, Payload: json.RawMessage(`{"tool":"t","result":"ok"}`)}, "approved call to t ran: ok"},
		{DomainEvent{Type: EventAgentCreated, Payload: json.RawMessage(`{"name":"bot"}`)}, "Ann created agent bot"},
		{DomainEvent{Type: EventAgentRevoked, SubjectID: "a9"}, "Ann revoked agent a9"},
		{DomainEvent{Type: EventKnowledgeIngested, Payload: json.RawMessage(`{"title":"Summary: X"}`)}, "Ann ingested Summary: X"},
		{DomainEvent{Type: "task.created"}, "Ann task.created"},
	}
	for _, c := range cases {
		if got := c.e.Summary("Ann"); got != c.want {
			t.Errorf("%s: got %q want %q", c.e.Type, got, c.want)
		}
	}
	e := DomainEvent{Type: EventAgentRevoked, ActorID: "id1", SubjectID: "a9"}
	if !strings.HasPrefix(e.Summary(""), "id1 ") {
		t.Errorf("falls back to the actor id: %q", e.Summary(""))
	}
}
