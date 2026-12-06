package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

type SearchInput struct {
	Query string   `json:"query" jsonschema:"short keyword query, 1-6 distinctive words (not a full sentence); search again with synonyms or related terms when results are thin"`
	Limit int      `json:"limit,omitempty" jsonschema:"maximum results, 1-50, defaults to 10"`
	Kinds []string `json:"kinds,omitempty" jsonschema:"restrict hits to these kinds: zettel, topic, source, event, company; omit for all"`
}

type SearchResult struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	Title     string  `json:"title"`
	Snippet   string  `json:"snippet"`
	Lifecycle string  `json:"lifecycle"`
	Score     float64 `json:"score"`
}

type SearchOutput struct {
	Mode    string         `json:"mode" jsonschema:"how hits were found: keyword (default), hybrid or semantic"`
	Results []SearchResult `json:"results"`
}

func normalizeSearchInput(input SearchInput) (SearchInput, error) {
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" {
		return input, fmt.Errorf("query is required")
	}
	if input.Limit < 0 {
		return input, fmt.Errorf("limit must be non-negative")
	}
	if input.Limit == 0 {
		input.Limit = 10
	}
	if input.Limit > 50 {
		return input, fmt.Errorf("limit exceeds maximum of 50")
	}
	for _, k := range input.Kinds {
		switch k {
		case domain.SearchKindZettel, domain.SearchKindTopic, domain.SearchKindSource, domain.SearchKindEvent, domain.SearchKindCompany:
		default:
			return input, fmt.Errorf("unknown kind %q: use zettel, topic, source, event or company", k)
		}
	}
	return input, nil
}

const searchToolDescription = `Keyword search over the knowledge base: zettels (notes), topics, sources, events (including imported news) and company profiles. Matching is word-based with stemming (deploying finds deployed) and prefix matching, not meaning-based: YOU are the semantic layer. Use short queries of 1-6 distinctive words, not full questions. If results are empty or thin, re-query with synonyms, related terms, or other wording (for example "release" then "deploy", "rollout") and merge what you find; run several searches rather than one long one. Results are ordered by score (0-1, higher is better) and each has a kind (zettel, topic, source, event, company), a title, and a snippet with matches in [brackets]. Judge relevance yourself from the snippets. Filter with kinds, size with limit.`

func registerSearchTool(server *mcpsdk.Server, logger *slog.Logger, searchSvc *services.SearchService) {
	mcpsdk.AddTool(server, &mcpsdk.Tool{
		Name:        "kb.search",
		Annotations: toolAnnotations("Search knowledge base", true),
		Description: searchToolDescription,
	}, searchToolHandler(logger, searchSvc))
}

func searchToolHandler(logger *slog.Logger, searchSvc *services.SearchService) func(context.Context, *mcpsdk.CallToolRequest, SearchInput) (*mcpsdk.CallToolResult, SearchOutput, error) {
	return func(ctx context.Context, req *mcpsdk.CallToolRequest, input SearchInput) (*mcpsdk.CallToolResult, SearchOutput, error) {
		normalized, err := normalizeSearchInput(input)
		if err != nil {
			return nil, SearchOutput{}, err
		}
		logger.InfoContext(ctx, "mcp search requested", "query", normalized.Query, "limit", normalized.Limit)

		resp, err := searchSvc.Query(ctx, services.SearchOptions{Query: normalized.Query, Limit: normalized.Limit, Kinds: normalized.Kinds})
		if err != nil {
			return nil, SearchOutput{}, err
		}

		output := SearchOutput{
			Mode:    resp.Mode,
			Results: make([]SearchResult, 0, len(resp.Results)),
		}
		for _, r := range resp.Results {
			output.Results = append(output.Results, SearchResult{
				ID:        r.ID,
				Kind:      r.Kind,
				Title:     r.Title,
				Snippet:   r.Snippet,
				Lifecycle: r.Lifecycle,
				Score:     r.Score,
			})
		}

		return &mcpsdk.CallToolResult{}, output, nil
	}
}
