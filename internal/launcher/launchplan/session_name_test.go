package launchplan

import (
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
)

func TestSessionNamePrefix(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		project gitproject.Project
		want    string
	}{
		{
			"linked worktree uses primary checkout",
			gitproject.Project{WorktreeRoot: "/src/project-feature", PrimaryRoot: "/src/project", Branch: "feature"},
			"agents-safe-project-feature-",
		},
		{
			"components are normalized and truncated",
			gitproject.Project{
				PrimaryRoot: "/src/P-r-o-j-e-c-t-01234567890123456789",
				Branch:      "Feature/Fix-Login-and-a-long-description",
			},
			"agents-safe-p-r-o-j-e-c-t-0123456789-feature-fix-logi-",
		},
		{
			"detached commit",
			gitproject.Project{PrimaryRoot: "/src/project", Branch: "detached-" + strings.Repeat("a", 40)},
			"agents-safe-project-detached-",
		},
		{
			"detached SHA-256 commit",
			gitproject.Project{PrimaryRoot: "/src/project", Branch: "detached-" + strings.Repeat("b", 64)},
			"agents-safe-project-detached-",
		},
		{
			"branch named like a detached ref keeps its name",
			gitproject.Project{PrimaryRoot: "/src/project", Branch: "detached-work"},
			"agents-safe-project-detached-work-",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := sessionNamePrefix(test.project); got != test.want {
				t.Fatalf("sessionNamePrefix() = %q, want %q", got, test.want)
			}
		})
	}
}
