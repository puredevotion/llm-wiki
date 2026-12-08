package turso

import (
	"testing"

	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func TestMessageContract(t *testing.T) { repotest.MessageContract(t, setupAgentDB(t).Messages()) }
