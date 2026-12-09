package launchcli

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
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

// resolvedLaunch is the launch view of the fixture: what ResolveConfig hands to the product warnings.
func (fixture *ompPortsFixture) resolvedLaunch(t *testing.T) cli.ResolvedConfig {
	t.Helper()
	input := fixture.input
	resolution, err := launchplan.ResolveWithHostHome(input.Project, input.Defaults, input.Config, fixture.home)
	if err != nil {
		t.Fatal(err)
	}
	return cli.ResolvedConfig{
		Plan:          resolution.Plan,
		Options:       launchplan.Options{NoHostPorts: input.Config.Common.NoHostPorts},
		ProjectConfig: fixture.input.Config,
		HostHome:      fixture.home,
	}
}

// gaps runs OMPGaps over the fixture's launch, as ResolveConfig does; the invocation overrides nothing.
func (fixture *ompPortsFixture) gaps(t *testing.T) []string {
	t.Helper()
	input := fixture.input
	return OMPGaps(input.Project, input.Host, launcher.ResolvedProjectConfig{
		Config: input.Config, Layered: input.Config, Defaults: input.Defaults,
		Resolution: launchplan.Resolution{Plan: fixture.resolvedLaunch(t).Plan},
	})
}

// withoutRole drops a mount role from the fixture configuration.
func (fixture *ompPortsFixture) withoutRole(role projectenv.MountRole) {
	fixture.input.Config.Common.Mounts = slices.DeleteFunc(slices.Clone(fixture.input.Config.Common.Mounts),
		func(mount projectenv.MountConfig) bool { return mount.Role == role })
}

// TestOMPGapsListWhatUpdateAdds: the port item of the gap block is exactly what agents-safe init --update would add,
// so the Fix line clears it. A candidate an MCP endpoint holds on that port (any literal), a port already
// forwarded, forwarding turned off, no shared OMP state, and a skipped discovery are no gap. The worktree .env is a
// source too. The item is never a warning line.
func TestOMPGapsListWhatUpdateAdds(t *testing.T) {
	t.Setenv("OMP_AUTH_ENCRYPT", "false")
	const prefix = "OMP configuration names host ports this worktree does not forward: "
	tests := []struct {
		name   string
		change func(*testing.T, *ompPortsFixture)
		want   []string
	}{
		{"plain missing port", func(*testing.T, *ompPortsFixture) {},
			[]string{prefix + "strata = 47831 (" + modelsSource + ")"}},
		{"worktree .env", func(t *testing.T, fixture *ompPortsFixture) {
			fixture.write(t, filepath.Join(fixture.root, ".env"), "OPENAI_BASE_URL=http://localhost:8000/v1\n")
		}, []string{prefix + "strata = 47831 (" + modelsSource + "), openai = 8000 (.env)"}},
		{"name taken by another port", func(_ *testing.T, fixture *ompPortsFixture) {
			fixture.input.Config.HostPorts = map[string]int{"strata": 5000}
		}, []string{prefix + "strata_2 = 47831 (" + modelsSource + ")"}},
		{"port forwarded under another name", func(_ *testing.T, fixture *ompPortsFixture) {
			fixture.input.Config.HostPorts = map[string]int{"llm": 47831}
		}, nil},
		{"MCP endpoint at the same IPv4 literal", func(t *testing.T, fixture *ompPortsFixture) {
			fixture.mcp(t, "http://127.0.0.1:47831/mcp")
		}, nil},
		{"MCP endpoint at another literal", func(t *testing.T, fixture *ompPortsFixture) {
			fixture.mcp(t, "http://[::1]:47831/mcp")
		}, nil},
		{"forwarding disabled", func(_ *testing.T, fixture *ompPortsFixture) {
			fixture.input.Config.Common.NoHostPorts = true
		}, nil},
		{"channel role omitted", func(_ *testing.T, fixture *ompPortsFixture) {
			fixture.withoutRole(projectenv.RoleHostMCPChannel)
		}, nil},
		{"no OMP state", func(_ *testing.T, fixture *ompPortsFixture) {
			fixture.withoutRole(projectenv.RoleOMPState)
		}, nil},
		{"no usable runtime directory", func(t *testing.T, _ *ompPortsFixture) {
			t.Setenv("XDG_RUNTIME_DIR", "")
		}, nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newOMPPortsFixture(t)
			t.Setenv("XDG_RUNTIME_DIR", fixture.runtimeDir)
			fixture.models(t, map[string]string{"strata": "http://127.0.0.1:47831/v1"})
			test.change(t, fixture)
			if got := fixture.gaps(t); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("OMPGaps = %#v, want %#v", got, test.want)
			}
			if got := OMPWarnings(fixture.resolvedLaunch(t)); got != nil {
				t.Fatalf("OMPWarnings = %#v, want no warning for a port", got)
			}
		})
	}
}

// TestOMPGapsMatchUpdateForIPv6MCPLiteral: a model at [::1]:P served by an MCP endpoint at [::1]:P is no gap.
func TestOMPGapsMatchUpdateForIPv6MCPLiteral(t *testing.T) {
	fixture := newOMPPortsFixture(t)
	t.Setenv("XDG_RUNTIME_DIR", fixture.runtimeDir)
	fixture.mcp(t, "http://[::1]:9002/mcp")
	fixture.models(t, map[string]string{"b": "http://[::1]:9002/v1"})
	if got := fixture.gaps(t); got != nil {
		t.Fatalf("OMPGaps = %#v, want no gap", got)
	}
}
