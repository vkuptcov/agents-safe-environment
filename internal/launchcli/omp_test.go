package launchcli

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/ompconfig"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

func ompResolved(hostAgentDir string, withRole bool) cli.ResolvedConfig {
	resolved := cli.ResolvedConfig{HostHome: "/home/dev"}
	if withRole {
		resolved.Plan = launchplan.Plan{Provenance: []launchplan.MountProvenance{{
			Mount: launchplan.BindMount{Source: hostAgentDir, Target: "/home/dev/.omp/agent"},
			Roles: []projectenv.MountRole{projectenv.RoleOMPState},
		}}}
	}
	return resolved
}

func TestOMPWarnings(t *testing.T) {
	t.Setenv("OMP_AUTH_ENCRYPT", "")
	tests := []struct {
		name   string
		role   bool
		config string
		want   []string
	}{
		{"no role", false, "", nil},
		{"role and false", true, "auth:\n  encrypt: false\n", nil},
		{"role and missing", true, "", []string{ompconfig.CredentialWarning}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			if test.config != "" {
				if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(test.config), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got := OMPWarnings(ompResolved(dir, test.role))
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("OMPWarnings = %#v, want %#v", got, test.want)
			}
		})
	}
}

// TestOMPGapsNameUnforwardedPorts: with shared OMP state, a loopback port OMP configuration names and the worktree
// does not forward is a gap item, without a command of its own (the gap block carries it) and not a warning;
// forwarded ports, disabled forwarding, and a host without shared OMP state are no gap.
func TestOMPGapsNameUnforwardedPorts(t *testing.T) {
	t.Setenv("OMP_AUTH_ENCRYPT", "false")
	const models = "providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n"
	const want = `OMP configuration names host ports this worktree does not forward: strata = 47831 ` +
		`(~/.omp/agent/models.yml)`
	tests := []struct {
		name       string
		role       bool
		hostPorts  map[string]int
		noForwards bool
		want       []string
	}{
		{"built-in set only", true, nil, false, []string{want}},
		{"port forwarded under another name", true, map[string]int{"llm": 47831}, false, nil},
		{"forwarding disabled", true, nil, true, nil},
		{"no role", false, nil, false, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			home := t.TempDir()
			agentDir := filepath.Join(home, ".omp", "agent")
			if err := os.MkdirAll(agentDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(agentDir, "models.yml"), []byte(models), 0o600); err != nil {
				t.Fatal(err)
			}
			resolved := ompResolved(agentDir, test.role)
			resolved.HostHome = home
			if test.role {
				resolved.Plan.Provenance[0].Mount.Target = agentDir
			}
			resolved.Plan.ProjectRoot = t.TempDir()
			resolved.ProjectConfig.HostPorts = test.hostPorts
			resolved.Options.NoHostPorts = test.noForwards
			resolved.Plan.HostMCPChannel = true
			if got := OMPGaps(resolved); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("OMPGaps = %#v, want %#v", got, test.want)
			}
			if got := OMPWarnings(resolved); got != nil {
				t.Fatalf("OMPWarnings = %#v, want no warning for a port", got)
			}
		})
	}
}
