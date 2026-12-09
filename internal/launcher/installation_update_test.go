package launcher

import (
	"context"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
)

var installationUpdates = map[string]struct {
	target     installation
	mount      string
	entrypoint string
}{
	"codex": {
		codexInstallation, "type=volume,source=agents-safe-codex,target=/opt/agents-safe/codex",
		"/usr/local/bin/codex-safe-update",
	},
	"claude": {
		claudeInstallation, "type=volume,source=agents-safe-claude,target=/opt/agents-safe/claude",
		"/usr/local/bin/claude-safe-update",
	},
	"omp": {
		ompInstallation, "type=volume,source=agents-safe-omp,target=/opt/agents-safe/omp",
		"/usr/local/bin/omp-safe-update",
	},
	"cline": {
		clineInstallation, "type=volume,source=agents-safe-cline,target=/opt/agents-safe/cline",
		"/usr/local/bin/cline-safe-update",
	},
}

func TestInstallationUpdateRunsIsolatedMaintenanceContainer(t *testing.T) {
	t.Parallel()
	for name, test := range installationUpdates {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runner := &fakeCommandRunner{}
			err := test.target.update(
				context.Background(), dockercli.New("docker", runner), "agents-safe-mvp:local", io.Discard, io.Discard,
			)
			if err != nil {
				t.Fatalf("update() error = %v", err)
			}
			want := []string{
				"docker", "run", "--rm", "--mount", test.mount, "--entrypoint", test.entrypoint, "agents-safe-mvp:local",
			}
			if !reflect.DeepEqual(runner.runCalls, [][]string{want}) {
				t.Fatalf("run calls = %#v, want %#v", runner.runCalls, [][]string{want})
			}
			joined := strings.Join(want, " ")
			for _, forbidden := range []string{"--name", "sysbox-runc", "docker.sock", "--workdir", "--env", "type=bind"} {
				if strings.Contains(joined, forbidden) {
					t.Fatalf("maintenance argv contains %q: %#v", forbidden, want)
				}
			}
		})
	}
}

func TestInstallationUpdatePreservesContainerExitCode(t *testing.T) {
	t.Parallel()
	for name, test := range installationUpdates {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runner := &fakeCommandRunner{runErrors: []error{fakeExitError{code: 23}}}
			err := test.target.update(
				context.Background(), dockercli.New("docker", runner), "agents-safe-mvp:local", io.Discard, io.Discard,
			)
			if err == nil || dockercli.ExitCode(err) != 23 {
				t.Fatalf("update() error = %v, exit = %d", err, dockercli.ExitCode(err))
			}
		})
	}
}
