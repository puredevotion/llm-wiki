package services

import (
	"context"
	"fmt"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

type fakeIndex struct {
	results []*domain.SearchResult
	fail    bool
	got     domain.SearchQuery
}

func (f *fakeIndex) SearchAll(ctx context.Context, q domain.SearchQuery) ([]*domain.SearchResult, error) {
	f.got = q
	if f.fail {
		return nil, fmt.Errorf("index down")
	}
	return f.results, nil
}

func TestSearchKeywordOnlyWhenEmbeddingsNotConfigured(t *testing.T) {
	idx := &fakeIndex{results: []*domain.SearchResult{
		{ID: "z1", Kind: "zettel", Title: "A", Score: 0.9},
		{ID: "t1", Kind: "topic", Title: "B", Score: 0.4},
	}}
	svc := NewSearchService(&mockSearchZettelRepo{}, nil, nil).WithIndex(idx)
	resp, err := svc.Query(context.Background(), SearchOptions{Query: "deploy", Limit: 5, Kinds: []string{"zettel", "topic"}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Mode != domain.SearchModeKeyword || len(resp.Results) != 2 || resp.Results[0].Kind != "zettel" {
		t.Fatalf("resp: %+v", resp)
	}
	if idx.got.Text != "deploy" || idx.got.Limit != 5 || len(idx.got.Kinds) != 2 {
		t.Errorf("index query: %+v", idx.got)
	}
}

func TestSearchSemanticFailuresNeverFailKeyword(t *testing.T) {
	idx := &fakeIndex{results: []*domain.SearchResult{{ID: "z1", Kind: "zettel", Title: "A", Score: 0.9}}}
	ctx := context.Background()
	cases := map[string]*SearchService{
		"embeddings error": NewSearchService(&mockSearchZettelRepo{}, &mockVectorRepo{ids: []string{"z9"}}, &mockEmbeddingsClient{fail: true}).WithIndex(idx),
		"vector error":     NewSearchService(&mockSearchZettelRepo{}, &mockVectorRepo{fail: true}, &mockEmbeddingsClient{}).WithIndex(idx),
		"vectors nil":      NewSearchService(&mockSearchZettelRepo{}, nil, &mockEmbeddingsClient{}).WithIndex(idx),
	}
	for name, svc := range cases {
		resp, err := svc.Query(ctx, SearchOptions{Query: "deploy"})
		if err != nil {
			t.Errorf("%s: unexpected error %v", name, err)
			continue
		}
		if resp.Mode != domain.SearchModeKeyword || len(resp.Results) != 1 {
			t.Errorf("%s: %+v", name, resp)
		}
	}
}

func TestSearchHybridWhenSemanticContributes(t *testing.T) {
	idx := &fakeIndex{results: []*domain.SearchResult{
		{ID: "z1", Kind: "zettel", Title: "A", Score: 0.5},
		{ID: "z2", Kind: "zettel", Title: "B", Score: 0.4},
	}}
	zr := &mockSearchZettelRepo{zettels: map[string]*domain.Zettel{
		"z2": {ID: "z2", Title: "B", Body: "body", Lifecycle: "evergreen"},
		"z3": {ID: "z3", Title: "Semantic only", Body: "body", Lifecycle: "evergreen"},
	}}
	svc := NewSearchService(zr, &mockVectorRepo{ids: []string{"z2", "z3", "gone"}}, &mockEmbeddingsClient{}).WithIndex(idx)
	resp, err := svc.Query(context.Background(), SearchOptions{Query: "deploy", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Mode != domain.SearchModeHybrid {
		t.Fatalf("mode %q", resp.Mode)
	}
	ids := []string{}
	for _, r := range resp.Results {
		ids = append(ids, r.ID)
	}
	if len(ids) != 3 || ids[0] != "z2" {
		t.Errorf("z2 matches both halves and should lead: %v", ids)
	}
	// Semantic is zettel-only, so a kinds filter without zettels skips it.
	resp, _ = svc.Query(context.Background(), SearchOptions{Query: "deploy", Kinds: []string{"topic"}})
	if resp.Mode != domain.SearchModeKeyword {
		t.Errorf("mode with topic-only filter: %q", resp.Mode)
	}
}

func TestSearchErrorsOnlyWhenNothingWorks(t *testing.T) {
	ctx := context.Background()
	failing := &fakeIndex{fail: true}
	if _, err := NewSearchService(&mockSearchZettelRepo{}, nil, nil).WithIndex(failing).Query(ctx, SearchOptions{Query: "x"}); err == nil {
		t.Error("keyword failure without semantic must error")
	}
	svc := NewSearchService(&mockSearchZettelRepo{zettels: map[string]*domain.Zettel{"z1": {ID: "z1", Title: "T", Body: "B"}}},
		&mockVectorRepo{ids: []string{"z1"}}, &mockEmbeddingsClient{}).WithIndex(failing)
	resp, err := svc.Query(ctx, SearchOptions{Query: "x"})
	if err != nil || resp.Mode != domain.SearchModeSemantic || len(resp.Results) != 1 {
		t.Errorf("semantic-only fallback: %+v %v", resp, err)
	}
	if _, err := svc.Query(ctx, SearchOptions{Query: "  "}); err == nil {
		t.Error("blank query must error")
	}
}

func TestSearchWithoutIndexUsesZettelRepoAndKeepsOrder(t *testing.T) {
	zr := &mockSearchZettelRepo{results: []*domain.Zettel{
		{ID: "a", Title: "A", Body: "first"}, {ID: "b", Title: "B", Body: "second"},
	}}
	resp, err := NewSearchService(zr, nil, nil).Query(context.Background(), SearchOptions{Query: "q"})
	if err != nil || resp.Mode != domain.SearchModeKeyword || len(resp.Results) != 2 {
		t.Fatalf("%+v %v", resp, err)
	}
	if resp.Results[0].ID != "a" || resp.Results[0].Score <= resp.Results[1].Score || resp.Results[0].Kind != "zettel" {
		t.Errorf("order/score/kind: %+v", resp.Results)
	}
	// Topic-only filter cannot be served by the zettel fallback.
	resp, _ = NewSearchService(zr, nil, nil).Query(context.Background(), SearchOptions{Query: "q", Kinds: []string{"topic"}})
	if len(resp.Results) != 0 {
		t.Errorf("topic filter: %+v", resp.Results)
	}
}
