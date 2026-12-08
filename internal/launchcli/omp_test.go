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
