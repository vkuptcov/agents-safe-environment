package launchplan

import (
	"path/filepath"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
)

const sessionProjectNameLimit = 24

// sessionNamePrefix is the readable part of a new session container name. Linked worktrees use the primary
// checkout directory, so a branch embedded in the worktree directory name does not appear in the name.
func sessionNamePrefix(project gitproject.Project) string {
	return "agents-safe-" + namePart(filepath.Base(project.PrimaryRoot), sessionProjectNameLimit) + "-"
}
