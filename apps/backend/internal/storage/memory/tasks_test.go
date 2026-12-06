package memory

import (
	"testing"

	"llm-wiki/apps/backend/internal/repositories/repotest"
)

func TestProjectContract(t *testing.T) { repotest.ProjectContract(t, NewStore().Projects()) }

func TestTaskContract(t *testing.T) {
	s := NewStore()
	repotest.TaskContract(t, s.Projects(), s.Tasks(), [2]string{"act1", "act2"})
}
