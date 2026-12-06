package mcp

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

type stubIndex struct{ got domain.SearchQuery }

func (s *stubIndex) SearchAll(_ context.Context, q domain.SearchQuery) ([]*domain.SearchResult, error) {
	s.got = q
	return []*domain.SearchResult{
		{ID: "t1", Kind: "topic", Title: "Kubernetes", Snippet: "[kubernetes]", Score: 0.8},
		{ID: "e1", Kind: "event", Title: "Review", Snippet: "x", Score: 0.3},
	}, nil
}

func TestSearchToolReportsKindsAndMode(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	idx := &stubIndex{}
	svc := services.NewSearchService(&mockZettelSearchSvcRepo{}, nil, nil).WithIndex(idx)
	_, out, err := searchToolHandler(logger, svc)(context.Background(), nil, SearchInput{Query: " k8s ", Kinds: []string{"topic", "event"}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Mode != "keyword" || len(out.Results) != 2 || out.Results[0].Kind != "topic" || out.Results[1].Kind != "event" {
		t.Fatalf("output: %+v", out)
	}
	if idx.got.Text != "k8s" || idx.got.Limit != 10 || len(idx.got.Kinds) != 2 {
		t.Errorf("index query: %+v", idx.got)
	}
	if in, err := normalizeSearchInput(SearchInput{Query: "q", Kinds: []string{"company"}}); err != nil || in.Kinds[0] != "company" {
		t.Errorf("company kind must be accepted: %v", err)
	}
	if _, err := normalizeSearchInput(SearchInput{Query: "q", Kinds: []string{"bogus"}}); err == nil {
		t.Error("unknown kind must be rejected")
	}
}

func TestSearchGuidanceForCallingModel(t *testing.T) {
	for _, want := range []string{"synonyms", "short", "kind", "score"} {
		if !strings.Contains(searchToolDescription, want) {
			t.Errorf("tool description should mention %q", want)
		}
	}
	for _, want := range []string{"synonyms", "kb.search"} {
		if !strings.Contains(serverInstructions, want) {
			t.Errorf("server instructions should mention %q", want)
		}
	}
}
