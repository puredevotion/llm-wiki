package services

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"llm-wiki/apps/backend/internal/clients/embeddings"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// SearchService is a keyword search over the knowledge base. The semantic
// layer is the calling model (it expands queries and judges relevance); the
// server only offers an optional embeddings half, which stays off unless an
// embeddings client is wired in, and which can never fail a search.
type SearchService struct {
	zettels repositories.ZettelRepository
	vectors repositories.VectorRepository
	embeds  embeddings.Client
	index   repositories.SearchIndex
}

func NewSearchService(zettels repositories.ZettelRepository, vectors repositories.VectorRepository, embeds embeddings.Client) *SearchService {
	return &SearchService{zettels: zettels, vectors: vectors, embeds: embeds}
}

// WithIndex enables the multi-kind keyword index (zettels, topics, sources,
// events). Without it only zettels are searched, through the zettel repository.
func (s *SearchService) WithIndex(idx repositories.SearchIndex) *SearchService {
	s.index = idx
	return s
}

// SearchOptions is a search request.
type SearchOptions struct {
	Query string
	Limit int
	Kinds []string // empty means all kinds
}

// SearchResponse carries the hits and how they were found.
type SearchResponse struct {
	Mode    string // keyword, hybrid or semantic
	Results []*domain.SearchResult
}

// Search returns just the results; see Query for the mode.
func (s *SearchService) Search(ctx context.Context, query string, limit int) ([]*domain.SearchResult, error) {
	resp, err := s.Query(ctx, SearchOptions{Query: query, Limit: limit})
	if err != nil {
		return nil, err
	}
	return resp.Results, nil
}

// Query runs the keyword search and, when embeddings are configured, merges
// semantic neighbours. A semantic failure is ignored; only a keyword failure
// with nothing from the semantic half is an error.
func (s *SearchService) Query(ctx context.Context, opts SearchOptions) (*SearchResponse, error) {
	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return nil, fmt.Errorf("query is required")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	q := domain.SearchQuery{Text: query, Limit: limit, Kinds: opts.Kinds}

	keyword, kErr := s.keyword(ctx, q)
	semantic := s.semantic(ctx, query, limit*2, q)
	if kErr != nil && len(semantic) == 0 {
		return nil, fmt.Errorf("search failed: %w", kErr)
	}
	if len(semantic) == 0 {
		return &SearchResponse{Mode: domain.SearchModeKeyword, Results: keyword}, nil
	}

	// Blend: a semantic neighbour adds 0.5/(1+rank) to the keyword score.
	byID := map[string]*domain.SearchResult{}
	order := []*domain.SearchResult{}
	for _, r := range keyword {
		byID[r.ID] = r
		order = append(order, r)
	}
	for i, r := range semantic {
		bonus := 0.5 / float64(i+1)
		if cur, ok := byID[r.ID]; ok {
			cur.Score += bonus
			continue
		}
		r.Score = bonus
		byID[r.ID] = r
		order = append(order, r)
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].Score > order[j].Score })
	if len(order) > limit {
		order = order[:limit]
	}
	mode := domain.SearchModeHybrid
	if len(keyword) == 0 {
		mode = domain.SearchModeSemantic
	}
	return &SearchResponse{Mode: mode, Results: order}, nil
}

func (s *SearchService) keyword(ctx context.Context, q domain.SearchQuery) ([]*domain.SearchResult, error) {
	if s.index != nil {
		return s.index.SearchAll(ctx, q)
	}
	if !q.WantsKind(domain.SearchKindZettel) {
		return []*domain.SearchResult{}, nil
	}
	zs, err := s.zettels.SearchZettels(ctx, q.Text, q.Limit)
	if err != nil {
		return nil, err
	}
	if len(zs) > q.Limit {
		zs = zs[:q.Limit]
	}
	terms := domain.ParseSearchTerms(q.Text)
	out := make([]*domain.SearchResult, 0, len(zs))
	for i, z := range zs {
		out = append(out, zettelResult(z, terms, 1.0/float64(i+1)))
	}
	return out, nil
}

// semantic returns zettel neighbours, or nil when embeddings are not
// configured, zettels are filtered out, or anything at all goes wrong.
func (s *SearchService) semantic(ctx context.Context, query string, limit int, q domain.SearchQuery) []*domain.SearchResult {
	if s.embeds == nil || s.vectors == nil || !q.WantsKind(domain.SearchKindZettel) {
		return nil
	}
	vec, err := s.embeds.Generate(ctx, query)
	if err != nil {
		return nil
	}
	ids, err := s.vectors.Search(ctx, domain.SearchKindZettel, vec, limit)
	if err != nil {
		return nil
	}
	terms := domain.ParseSearchTerms(query)
	var out []*domain.SearchResult
	for _, id := range ids {
		z, err := s.zettels.FindByID(ctx, id)
		if err != nil || z == nil {
			continue
		}
		out = append(out, zettelResult(z, terms, 0))
	}
	return out
}

func zettelResult(z *domain.Zettel, terms []string, score float64) *domain.SearchResult {
	return &domain.SearchResult{
		ID:        z.ID,
		Kind:      domain.SearchKindZettel,
		Title:     z.Title,
		Snippet:   domain.MakeSnippet(z.Body, terms, 200),
		Lifecycle: z.Lifecycle,
		Score:     score,
	}
}
