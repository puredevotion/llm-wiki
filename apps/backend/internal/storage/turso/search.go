package turso

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

const snippetRunes = 200

// SearchIndex returns the multi-kind keyword index.
func (s *Store) SearchIndex() repositories.SearchIndex { return &searchRepo{s} }

type searchRepo struct{ *Store }

// SearchAll runs one query per requested kind and merges by score.
//
// Zettels use FTS5 (porter stemming, title weighted over body, bm25), matched
// with OR across terms so natural-language questions still hit; the score
// blends normalised bm25 with the share of query terms the document contains.
// Topics, sources and events are small, so they use LIKE on each term and its
// crude stem; their score blends term coverage with a title hit.
func (r *searchRepo) SearchAll(ctx context.Context, q domain.SearchQuery) ([]*domain.SearchResult, error) {
	terms := domain.ParseSearchTerms(q.Text)
	if len(terms) == 0 {
		return []*domain.SearchResult{}, nil
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 10
	}
	all := []*domain.SearchResult{}
	for _, kind := range domain.SearchKinds {
		if !q.WantsKind(kind) {
			continue
		}
		var (
			hits []*domain.SearchResult
			err  error
		)
		switch kind {
		case domain.SearchKindZettel:
			hits, err = r.zettels(ctx, terms, limit)
		case domain.SearchKindTopic:
			hits, err = r.like(ctx, kind, terms, limit, "SELECT id, name, description, '' FROM topics WHERE ", []string{"name", "description"})
		case domain.SearchKindSource:
			hits, err = r.like(ctx, kind, terms, limit, "SELECT id, title, COALESCE(uri, ''), kind FROM sources WHERE ", []string{"title", "COALESCE(uri, '')"})
		case domain.SearchKindEvent:
			hits, err = r.like(ctx, kind, terms, limit, "SELECT id, title, body, kind FROM events WHERE ", []string{"title", "body"})
		case domain.SearchKindCompany:
			hits, err = r.like(ctx, kind, terms, limit, "SELECT id, name, description, '' FROM companies WHERE ", []string{"name", "aliases_json", "description"})
		}
		if err != nil {
			return nil, fmt.Errorf("search %s: %w", kind, err)
		}
		all = append(all, hits...)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Score > all[j].Score })
	if len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

func coverage(terms []string, text string) float64 {
	n := 0
	for _, t := range terms {
		if domain.TermMatches(text, t) {
			n++
		}
	}
	return float64(n) / float64(len(terms))
}

func (r *searchRepo) zettels(ctx context.Context, terms []string, limit int) ([]*domain.SearchResult, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT z.id, z.title, z.body, z.lifecycle, -bm25(zettels_fts, 6.0, 1.0)
		   FROM zettels_fts JOIN zettels z ON z.rowid = zettels_fts.rowid
		  WHERE zettels_fts MATCH ?
		  ORDER BY bm25(zettels_fts, 6.0, 1.0) LIMIT ?`,
		domain.FTSMatchOR(terms), limit*3)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type cand struct {
		res  *domain.SearchResult
		bm25 float64
		cov  float64
	}
	var cands []cand
	maxBM := 0.0
	for rows.Next() {
		var id, title, body, lifecycle string
		var bm float64
		if err := rows.Scan(&id, &title, &body, &lifecycle, &bm); err != nil {
			return nil, err
		}
		if bm > maxBM {
			maxBM = bm
		}
		cands = append(cands, cand{
			res: &domain.SearchResult{ID: id, Kind: domain.SearchKindZettel, Title: title, Lifecycle: lifecycle,
				Snippet: domain.MakeSnippet(body, terms, snippetRunes)},
			bm25: bm,
			cov:  coverage(terms, title+" "+body),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]*domain.SearchResult, 0, len(cands))
	for _, c := range cands {
		rel := 1.0
		if maxBM > 0 {
			rel = c.bm25 / maxBM
		}
		c.res.Score = round3(0.5*c.cov + 0.5*rel)
		out = append(out, c.res)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "%", `\%`)
	return strings.ReplaceAll(s, "_", `\_`)
}

// like matches rows where any column contains any term (or its crude stem).
// selectSQL must select id, title, text, extra and end with "WHERE ".
func (r *searchRepo) like(ctx context.Context, kind string, terms []string, limit int, selectSQL string, cols []string) ([]*domain.SearchResult, error) {
	var conds []string
	var args []any
	seen := map[string]bool{}
	for _, t := range terms {
		for _, p := range []string{t, domain.Stem(t)} {
			if seen[p] {
				continue
			}
			seen[p] = true
			for _, c := range cols {
				conds = append(conds, c+` LIKE ? ESCAPE '\'`)
				args = append(args, "%"+escapeLike(p)+"%")
			}
		}
	}
	args = append(args, limit*5)
	rows, err := r.db.QueryContext(ctx, selectSQL+"("+strings.Join(conds, " OR ")+") LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.SearchResult
	for rows.Next() {
		var id, title, text, extra string
		if err := rows.Scan(&id, &title, &text, &extra); err != nil {
			return nil, err
		}
		titleHit := 0.0
		if coverage(terms, title) > 0 {
			titleHit = 1
		}
		res := &domain.SearchResult{ID: id, Kind: kind, Title: title,
			Score: round3(0.5*coverage(terms, title+" "+text) + 0.5*titleHit)}
		if kind == domain.SearchKindTopic || text != "" {
			res.Snippet = domain.MakeSnippet(text, terms, snippetRunes)
		}
		if res.Snippet == "" {
			res.Snippet = domain.MakeSnippet(title, terms, snippetRunes)
		}
		out = append(out, res)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func round3(f float64) float64 { return float64(int(f*1000+0.5)) / 1000 }
