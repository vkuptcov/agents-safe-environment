package launchplan

import (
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
			"agents-safe-project-",
		},
		{
			"directory is normalized and truncated",
			gitproject.Project{PrimaryRoot: "/src/P-r-o-j-e-c-t-01234567890123456789", Branch: "main"},
			"agents-safe-p-r-o-j-e-c-t-0123456789-",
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
