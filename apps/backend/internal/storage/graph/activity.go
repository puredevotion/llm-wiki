package graph

import (
	"context"
	"fmt"
	"strings"

	lb "github.com/LadybugDB/go-ladybug"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// ActionIDPrefix prefixes the id of every Action node; the rest is the
// request id (or event id) the action was projected from.
const ActionIDPrefix = "act_"

// Activity returns the graph side of the activity query.
func (s *Store) Activity() repositories.ActivityGraph { return &activityRepo{s} }

type activityRepo struct{ *Store }

// relatedLabels are the node tables an Action can act on, with the property
// that names each.
var relatedLabels = []struct{ label, nameProp string }{
	{"Zettel", "title"}, {"Source", "title"}, {"Project", "name"}, {"Task", "title"}, {"Topic", "name"},
	{"Person", "name"}, {"Actor", "name"}, {"Approval", "tool"}, {"Company", "name"},
}

func (r *activityRepo) ActionKeys(ctx context.Context, entityID string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 50
	}
	conn, err := lb.OpenConnection(r.db)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	id := lit(entityID)
	queries := []string{
		// Actions on the entity itself, then on a node one hop away from it.
		fmt.Sprintf("MATCH (a:Action)-[:`ON`]->(t) WHERE t.id = '%s' RETURN DISTINCT a.id LIMIT %d", id, limit),
		fmt.Sprintf("MATCH (a:Action)-[:`ON`]->(t)-[]-(e) WHERE e.id = '%s' RETURN DISTINCT a.id LIMIT %d", id, limit),
	}
	seen := map[string]bool{}
	var keys []string
	for _, q := range queries {
		res, err := conn.Query(q)
		if err != nil {
			return nil, fmt.Errorf("activity graph query: %w", err)
		}
		for res.HasNext() {
			tuple, err := res.Next()
			if err != nil {
				res.Close()
				return nil, err
			}
			v, _ := tuple.GetValue(0)
			if s, _ := v.(string); s != "" {
				k := strings.TrimPrefix(s, ActionIDPrefix)
				if !seen[k] {
					seen[k] = true
					keys = append(keys, k)
				}
			}
		}
		res.Close()
	}
	if len(keys) > limit {
		keys = keys[:limit]
	}
	return keys, nil
}

func (r *activityRepo) Related(ctx context.Context, keys []string) (map[string][]domain.RelatedEntity, error) {
	out := map[string][]domain.RelatedEntity{}
	if len(keys) == 0 {
		return out, nil
	}
	conn, err := lb.OpenConnection(r.db)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	ids := make([]string, len(keys))
	for i, k := range keys {
		ids[i] = "'" + lit(ActionIDPrefix+k) + "'"
	}
	list := strings.Join(ids, ", ")
	for _, rl := range relatedLabels {
		q := fmt.Sprintf("MATCH (a:Action)-[:`ON`]->(t:%s) WHERE a.id IN [%s] RETURN a.id, t.id, t.%s", rl.label, list, rl.nameProp)
		res, err := conn.Query(q)
		if err != nil {
			return nil, fmt.Errorf("activity graph related %s: %w", rl.label, err)
		}
		for res.HasNext() {
			tuple, err := res.Next()
			if err != nil {
				res.Close()
				return nil, err
			}
			av, _ := tuple.GetValue(0)
			iv, _ := tuple.GetValue(1)
			nv, _ := tuple.GetValue(2)
			aid, _ := av.(string)
			id, _ := iv.(string)
			name, _ := nv.(string)
			key := strings.TrimPrefix(aid, ActionIDPrefix)
			out[key] = append(out[key], domain.RelatedEntity{Kind: strings.ToLower(rl.label), ID: id, Name: name})
		}
		res.Close()
	}
	return out, nil
}
