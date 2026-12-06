package turso

import (
	"testing"

	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func TestEventOutboxContract(t *testing.T) { repotest.EventOutboxContract(t, setupAgentDB(t).Events()) }

func TestAtomicityContract(t *testing.T) {
	s := setupAgentDB(t)
	repotest.AtomicityContract(t, s, s.Audit(), s.Events())
}
