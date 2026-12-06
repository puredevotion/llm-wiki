package e2e

import (
	"encoding/json"
	"net/url"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

// A note ingested through MCP is found by REST and MCP search with stemming,
// natural-language wording and syntax-heavy input, with no embeddings
// configured and no errors.
func TestIngestedNoteIsFoundByKeywordSearch(t *testing.T) {
	s := newStack(t)
	_, token := s.newAgent(t, "claude",
		domain.Grant{Pattern: "kb.ingest:write", Tier: domain.TierAllow},
		domain.Grant{Pattern: "kb.search:read", Tier: domain.TierAllow})
	cs := s.mcp(t, token)

	res := callTool(t, cs, "kb.ingest_summary", map[string]any{
		"project": "Platform", "participants": []string{"Ann"}, "topics": []string{"Kubernetes rollout"},
		"timestamp":   "2026-12-06T10:00:00Z",
		"summary":     "We deployed the billing service with a blue-green strategy and zero downtime.",
		"conclusions": []string{"Keep blue-green"},
	})
	if res.IsError {
		t.Fatalf("ingest: %v", res.Content)
	}

	for _, q := range []string{"deploying billing", "How did we release the billing service?", `"blue-green" AND (zero-downtime) NEAR*`, "kubernetes"} {
		code, body := s.rest(t, "GET", "/api/v1/search?q="+url.QueryEscape(q), token, "")
		var hits []domain.SearchResult
		if code != 200 || json.Unmarshal(body, &hits) != nil || len(hits) == 0 {
			t.Errorf("REST %q: %d %s", q, code, body)
		}
	}

	sres := callTool(t, cs, "kb.search", map[string]any{"query": "deploying", "kinds": []string{"zettel"}})
	if sres.IsError {
		t.Fatalf("mcp search: %v", sres.Content)
	}
	out := structured[struct {
		Mode    string `json:"mode"`
		Results []struct {
			Kind    string  `json:"kind"`
			Snippet string  `json:"snippet"`
			Score   float64 `json:"score"`
		} `json:"results"`
	}](t, sres.StructuredContent)
	if out.Mode != "keyword" || len(out.Results) == 0 || out.Results[0].Kind != "zettel" || out.Results[0].Snippet == "" {
		t.Errorf("mcp output: %+v", out)
	}
	topic := callTool(t, cs, "kb.search", map[string]any{"query": "kubernetes", "kinds": []string{"topic"}})
	o := structured[struct {
		Results []struct {
			Kind string `json:"kind"`
		} `json:"results"`
	}](t, topic.StructuredContent)
	if len(o.Results) == 0 || o.Results[0].Kind != "topic" {
		t.Errorf("topic hit expected: %v", topic.StructuredContent)
	}
}
