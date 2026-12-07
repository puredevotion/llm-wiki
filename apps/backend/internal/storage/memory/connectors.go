package memory

import (
	"context"
	"sort"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// Connectors is the in-memory ConnectorRepository.
type Connectors struct{ *Store }

var _ repositories.ConnectorRepository = Connectors{}

func (s *Store) Connectors() Connectors { return Connectors{s} }

func cloneConnector(c *domain.Connector) *domain.Connector {
	cp := *c
	cp.Config = map[string]string{}
	for k, v := range c.Config {
		cp.Config[k] = v
	}
	cp.SecretsSealed = append([]byte(nil), c.SecretsSealed...)
	return &cp
}

func (r Connectors) Get(_ context.Context, kind string) (*domain.Connector, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.connectors[kind]; ok {
		return cloneConnector(c), nil
	}
	return nil, nil
}

func (r Connectors) List(_ context.Context) ([]*domain.Connector, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*domain.Connector, 0, len(r.connectors))
	for _, c := range r.connectors {
		out = append(out, cloneConnector(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out, nil
}

func (r Connectors) Save(_ context.Context, c *domain.Connector) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connectors[c.Kind] = cloneConnector(c)
	return nil
}

func (r Connectors) Delete(_ context.Context, kind string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.connectors, kind)
	return nil
}
