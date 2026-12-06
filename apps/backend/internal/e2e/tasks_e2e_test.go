package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

func structured[T any](t *testing.T, v any) T {
	t.Helper()
	var out T
	b, _ := json.Marshal(v)
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return out
}

// An agent creates a project and a task and moves it through MCP, a human
// marks it done over REST, and the activity query returns the who/what/when
// chain with the related project and task.
func TestTaskLifecycleActivityChain(t *testing.T) {
	s := newStack(t)
	agent, token := s.newAgent(t, "claude",
		domain.Grant{Pattern: "kb.projects:write", Tier: domain.TierAllow},
		domain.Grant{Pattern: "kb.tasks:write", Tier: domain.TierAllow},
		domain.Grant{Pattern: "kb.tasks:read", Tier: domain.TierAllow},
		domain.Grant{Pattern: "admin.activity:read", Tier: domain.TierAllow})
	cs := s.mcp(t, token)

	pres := callTool(t, cs, "kb.manage_project", map[string]any{"action": "create", "name": "Website"})
	if pres.IsError {
		t.Fatalf("project: %v", pres.Content)
	}
	proj := structured[struct {
		Project domain.Project `json:"project"`
	}](t, pres.StructuredContent).Project
	tres := callTool(t, cs, "kb.manage_task", map[string]any{"action": "create", "title": "Draft landing page", "project_id": proj.ID})
	if tres.IsError {
		t.Fatalf("task: %v", tres.Content)
	}
	task := structured[struct {
		Task domain.Task `json:"task"`
	}](t, tres.StructuredContent).Task
	if mres := callTool(t, cs, "kb.manage_task", map[string]any{"action": "move", "task_id": task.ID, "status": "next"}); mres.IsError {
		t.Fatalf("move: %v", mres.Content)
	}

	code, body := s.rest(t, "PATCH", "/api/v1/tasks/"+task.ID, "owner-token", `{"status":"done"}`)
	if code != http.StatusOK {
		t.Fatalf("human done: %d %s", code, body)
	}
	s.drain(t)

	rows := s.activity(t, token, "?entity="+task.ID)
	byType := map[string]activityRow{}
	for _, r := range rows {
		byType[r.Type] = r
	}
	for _, typ := range []string{domain.EventTaskCreated, domain.EventTaskMoved, domain.EventTaskCompleted} {
		r, ok := byType[typ]
		if !ok {
			t.Fatalf("no %s in task activity: %+v", typ, rows)
		}
		if r.SubjectID != task.ID || r.SubjectKind != "task" || r.OccurredAt == "" {
			t.Fatalf("%s what/when: %+v", typ, r)
		}
		if !r.relates("task", task.ID) || !r.relates("project", proj.ID) {
			t.Fatalf("%s related: %+v", typ, r.Related)
		}
	}
	if c := byType[domain.EventTaskCreated]; c.ActorID != agent.ID || c.ActorName != "claude" || !strings.Contains(c.Summary, "Draft landing page") {
		t.Fatalf("created by the agent: %+v", c)
	}
	if m := byType[domain.EventTaskMoved]; m.ActorID != agent.ID || !strings.Contains(m.Summary, "inbox to next") {
		t.Fatalf("moved by the agent: %+v", m)
	}
	done := byType[domain.EventTaskCompleted]
	if done.ActorID != s.owner.ID || done.ActorName != s.owner.Name {
		t.Fatalf("completed by the human: %+v", done)
	}

	// The project's activity includes its own creation and its tasks'.
	seen := map[string]bool{}
	proRows := s.activity(t, token, "?entity="+proj.ID)
	for _, r := range proRows {
		seen[r.Type] = true
	}
	for _, typ := range []string{domain.EventProjectCreated, domain.EventTaskCreated, domain.EventTaskCompleted} {
		if !seen[typ] {
			t.Fatalf("project activity lacks %s: %+v", typ, proRows)
		}
	}
	for _, r := range s.activity(t, token, "?actor="+s.owner.ID) {
		if r.ActorID != s.owner.ID {
			t.Fatalf("actor filter: %+v", r)
		}
	}

	// The timeline carries the same facts.
	events, err := s.timeline.FetchTimeline(context.Background(), nil, nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if strings.Contains(e.Title, "completed task") {
			found = true
		}
	}
	if !found {
		t.Fatalf("timeline lacks the completion: %+v", events)
	}
}
