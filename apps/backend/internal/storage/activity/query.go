// Package activity composes the activity read model: the graph says which
// actions are connected to an entity and what they acted on, the event store
// says who did what and when. Cypher and SQL stay in their own adapters; this
// package only joins their answers behind repositories.ActivityQuery.
package activity

import (
	"context"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// Query implements repositories.ActivityQuery.
type Query struct {
	events repositories.EventOutbox
	graph  repositories.ActivityGraph
}

// New joins an event store and a graph.
func New(events repositories.EventOutbox, graph repositories.ActivityGraph) *Query {
	return &Query{events: events, graph: graph}
}

// subjectKinds maps event subject kinds to the entity kind they are listed
// as. Tool names are not entities.
var subjectKinds = map[string]string{"approval": "approval", "agent": "actor", "zettel": "zettel"}

func (q *Query) Query(ctx context.Context, f domain.EventFilter) ([]*domain.Activity, error) {
	if f.Entity != "" {
		keys, err := q.graph.ActionKeys(ctx, f.Entity, 200)
		if err != nil {
			return nil, err
		}
		f.ActionKeys = keys
	}
	acts, err := q.events.Query(ctx, f)
	if err != nil {
		return nil, err
	}
	if acts == nil {
		acts = []*domain.Activity{}
	}
	keys := make([]string, 0, len(acts))
	for _, a := range acts {
		keys = append(keys, key(a))
	}
	related, err := q.graph.Related(ctx, keys)
	if err != nil {
		return nil, err
	}
	for _, a := range acts {
		if a.ActorName == "" {
			a.ActorName = a.ActorID
		}
		a.Related = append([]domain.RelatedEntity{}, related[key(a)]...)
		if kind, ok := subjectKinds[a.SubjectKind]; ok && a.SubjectID != "" && !has(a.Related, a.SubjectID) {
			a.Related = append(a.Related, domain.RelatedEntity{Kind: kind, ID: a.SubjectID})
		}
	}
	return acts, nil
}

// key is the Action node key of an activity: its request id, else its id.
func key(a *domain.Activity) string {
	if a.RequestID != "" {
		return a.RequestID
	}
	return a.ID
}

func has(list []domain.RelatedEntity, id string) bool {
	for _, r := range list {
		if r.ID == id {
			return true
		}
	}
	return false
}
