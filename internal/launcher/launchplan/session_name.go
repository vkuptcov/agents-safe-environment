package launchplan

import (
	"encoding/hex"
	"path/filepath"
	"strings"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
)

const (
	sessionProjectNameLimit = 24
	sessionBranchNameLimit  = 16
)

// sessionNamePrefix is the readable part of a new session container name. Linked worktrees use the primary
// checkout directory, so a branch embedded in the worktree directory name does not repeat.
func sessionNamePrefix(project gitproject.Project) string {
	branch := project.Branch
	if commit, detached := strings.CutPrefix(branch, "detached-"); detached && (len(commit) == 40 || len(commit) == 64) {
		if _, err := hex.DecodeString(commit); err == nil {
			branch = "detached"
		}
	}
	return "agents-safe-" + namePart(filepath.Base(project.PrimaryRoot), sessionProjectNameLimit) +
		"-" + namePart(branch, sessionBranchNameLimit) + "-"
}
