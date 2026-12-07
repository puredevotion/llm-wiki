package memory

import (
	"testing"

	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func TestHASyncContract(t *testing.T) { repotest.HASyncContract(t, NewStore().HASync()) }
