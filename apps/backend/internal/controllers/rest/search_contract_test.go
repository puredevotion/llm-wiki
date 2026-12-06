package rest

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

type recordingIndex struct{ got domain.SearchQuery }

func (r *recordingIndex) SearchAll(_ context.Context, q domain.SearchQuery) ([]*domain.SearchResult, error) {
	r.got = q
	return []*domain.SearchResult{
		{ID: "z1", Kind: "zettel", Title: "Deploy notes", Snippet: "we [deployed] it", Lifecycle: "evergreen", Score: 0.9},
		{ID: "t1", Kind: "topic", Title: "Deployments", Snippet: "", Lifecycle: "", Score: 0.5},
	}, nil
}

func searchContractHandler(idx *recordingIndex) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	// Embeddings erroring must not matter: search stays keyword-only.
	svc := services.NewSearchService(&fakeRepos{}, &mockVectorRepo{}, failingEmbeds{}).WithIndex(idx)
	return NewServer(config.Config{AgentToken: testToken}, logger, nil, svc, nil, nil, nil, nil).Handler()
}

func TestSearchRESTContract(t *testing.T) {
	idx := &recordingIndex{}
	h := searchContractHandler(idx)

	r := serve(h, "GET", "/api/v1/search?q=deploying+%22AND%22+*&limit=500&kinds=zettel,topic", testToken, "")
	if r.Code != 200 {
		t.Fatalf("status %d %s", r.Code, r.Body.String())
	}
	if r.Header().Get("X-Search-Mode") != "keyword" {
		t.Errorf("mode header: %q", r.Header().Get("X-Search-Mode"))
	}
	// The body stays a bare array with the original fields plus kind.
	var raw []map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &raw); err != nil || len(raw) != 2 {
		t.Fatalf("body: %s (%v)", r.Body.String(), err)
	}
	for _, f := range []string{"id", "title", "snippet", "lifecycle", "score", "kind"} {
		if _, ok := raw[0][f]; !ok {
			t.Errorf("missing field %s: %v", f, raw[0])
		}
	}
	if idx.got.Limit != 50 || len(idx.got.Kinds) != 2 || idx.got.Text != `deploying "AND" *` {
		t.Errorf("query passed through: %+v", idx.got)
	}

	if r := serve(h, "GET", "/api/v1/search?q=x&kinds=company", testToken, ""); r.Code != http.StatusOK {
		t.Errorf("company kind: %d", r.Code)
	}
	if r := serve(h, "GET", "/api/v1/search?q=x&kinds=bogus", testToken, ""); r.Code != http.StatusBadRequest {
		t.Errorf("bad kind: %d", r.Code)
	}
	if r := serve(h, "GET", "/api/v1/search?q=x&limit=-3", testToken, ""); r.Code != 200 || idx.got.Limit != 10 {
		t.Errorf("negative limit: %d %+v", r.Code, idx.got)
	}
}
