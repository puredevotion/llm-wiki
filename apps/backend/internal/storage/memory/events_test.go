package memory

import (
	"testing"

	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func TestEventOutboxContract(t *testing.T) { repotest.EventOutboxContract(t, NewStore().Events()) }

func TestAtomicityContract(t *testing.T) {
	s := NewStore()
	repotest.AtomicityContract(t, s, s.Audit(), s.Events())
}
