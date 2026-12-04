package smoke_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
)

// hostPortName is the [host_ports] name the Cline tests give the stub host server.
const hostPortName = "llm"

func requireClineSmoke(t *testing.T, fixture *smokeFixture) {
	t.Helper()
	if _, err := os.Stat(fixture.launcher.clineBinary); err != nil {
		t.Skip("bin/cline-safe is missing; run make build first")
	}
}

// TestSysboxClineStateHubAndHostPort proves the Cline product boundary on a real Sysbox host: the managed
// binary runs from its read-only volume, a [host_ports] stub server answers at 127.0.0.1 and localhost, and
// the container hub keeps its discovery record and databases away from host Cline's.
func TestSysboxClineStateHubAndHostPort(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox Cline test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	requireClineSmoke(t, fixture)
	clineHome := filepath.Join(fixture.project.hostHome, ".cline")
	require.NoError(t, os.MkdirAll(clineHome, 0o755), "temporary Cline state must be created")
	stub := newHostMCPSentinel(t)
	writeHostPortsConfig(t, fixture.project.worktree, hostPortName+" = "+stub.port())
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	report := filepath.Join(fixture.project.worktree, "host-port.report")
	ready := filepath.Join(fixture.project.worktree, "host-port.ready")
	release := filepath.Join(fixture.project.worktree, "host-port.release")
	hold := fixture.launcher.start(fixture.project.worktree,
		"bash", "-c", probeLoopbackNames(stub.port(), "127.0.0.1", "localhost"), "bash", report, ready, release)
	fixture.waitForFile(ready, hold)
	observed := parseReport(t, report)
	require.Equal(t, stub.response, observed["127.0.0.1"],
		"the container must reach the host port at http://127.0.0.1:<port>")
	require.Equal(t, stub.response, observed["localhost"],
		"the container must reach the host port at http://localhost:<port>")

	inspection := fixture.docker.inspectContainer()
	requireMount(t, inspection, clineHome, clineHome, true)
	requireVolumeMount(t, inspection, launcher.ClineInstallationVolume, launcher.ClineInstallationRoot, false)
	require.Contains(t, inspection.Config.Labels["agents-safe.host-mcp"], "localhost:"+stub.port(),
		"the session label must record the forwarded port")
	require.Equal(t, clineHome, inspection.Config.Labels["agents-safe.cline-home"])

	version := fixture.launcher.startBinary(fixture.launcher.clineBinary, fixture.project.worktree, true, nil, "--version")
	version.requireExit(t, "cline-safe version")
	require.Regexp(t, `\d+\.\d+\.\d+`, version.stdout.String(), "cline-safe must run the managed Cline binary")
	require.Contains(t, version.stderr.String(),
		"Forwarding host endpoints: host_ports:"+hostPortName+" -> localhost:"+stub.port())
	require.Equal(t, inspection.ID, fixture.docker.inspectContainer().ID, "cline-safe must reuse the held session")

	hub := fixture.launcher.startBinary(fixture.launcher.clineBinary, fixture.project.worktree, true, nil,
		"hub", "ensure", "--json", "--cwd", fixture.project.worktree)
	hub.requireExit(t, "cline-safe hub ensure")
	_, err := os.Stat(filepath.Join(clineHome, "data", "locks", "hub"))
	require.True(t, os.IsNotExist(err), "the container hub must not write discovery files into host ~/.cline: %v", err)
	databases, err := filepath.Glob(filepath.Join(clineHome, "data", "agents-safe", "*", "db", "hub-runs-*.db"))
	require.NoError(t, err)
	require.Len(t, databases, 1, "container hub databases must live in one per-project directory")
	_, err = os.Stat(filepath.Join(clineHome, "data", "db"))
	require.True(t, os.IsNotExist(err), "the container hub must not open host Cline databases: %v", err)

	fixture.release(release, hold, "host-port hold command")
	fixture.docker.waitForContainerRemoval()
	requireHostOwnership(t, clineHome)
}

// TestSysboxClineSharesSessionsWithOtherLaunchers proves the one-set contract for cline-safe, codex-safe, and
// agents-safe: each enters a session another one created, in either order, with no per-product configuration.
// A session created by codex-safe or cline-safe is kept, so the next launch restarts that same container; one
// created by agents-safe is held live, so the next launch joins it while it runs. Every command must exit
// cleanly and print output, so a launch that fails before it executes cannot pass.
func TestSysboxClineSharesSessionsWithOtherLaunchers(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox Cline test", goSmokeEnv)
	}
	for _, testCase := range []struct{ creator, joiner string }{
		{"codex-safe", "cline-safe"},
		{"agents-safe", "cline-safe"},
		{"cline-safe", "codex-safe"},
		{"cline-safe", "agents-safe"},
	} {
		t.Run(testCase.creator+" then "+testCase.joiner, func(t *testing.T) {
			fixture := newSmokeFixture(t)
			requireClineSmoke(t, fixture)
			if _, err := os.Stat(fixture.launcher.productBinary); err != nil {
				t.Skip("bin/codex-safe is missing; run make build first")
			}
			stub := newHostMCPSentinel(t)
			writeHostPortsConfig(t, fixture.project.worktree, hostPortName+" = "+stub.port())
			t.Cleanup(func() { fixture.removeHostMCPSidecars() })

			var creatorID string
			var release func()
			live := testCase.creator == "agents-safe"
			if live {
				marker := filepath.Join(fixture.project.worktree, "creator.release")
				hold := fixture.launcher.start(fixture.project.worktree, "bash", "-c", waitScript, "bash", marker)
				fixture.docker.waitForContainer()
				creatorID = fixture.docker.inspectContainer().ID
				release = func() { fixture.release(marker, hold, "agents-safe creator hold") }
			} else {
				created := fixture.launcher.startBinaryWithFlags(fixture.launcher.binaryNamed(testCase.creator),
					fixture.project.worktree, true, []string{"--keep-container"}, true, nil, launcherCommand(testCase.creator)...)
				created.requireExit(t, testCase.creator+" creator")
				creatorID = fixture.docker.waitForContainerStop().ID
				release = func() {}
			}

			joined := fixture.launcher.startBinary(fixture.launcher.binaryNamed(testCase.joiner),
				fixture.project.worktree, true, nil, launcherCommand(testCase.joiner)...)
			joined.requireExit(t, testCase.joiner+" joiner")
			require.NotEmpty(t, strings.TrimSpace(joined.stdout.String()),
				"%s must run its command in the shared session\n%s", testCase.joiner, joined.diagnostics())
			if !live {
				require.Contains(t, joined.stderr.String(), "restarting persistent session container",
					"%s must restart the kept session\n%s", testCase.joiner, joined.diagnostics())
			}
			inspection := fixture.docker.inspectContainer()
			require.Equal(t, creatorID, inspection.ID,
				"%s must join the container %s created, not replace it\n%s", testCase.joiner, testCase.creator, joined.diagnostics())
			require.Contains(t, inspection.Config.Labels["agents-safe.host-mcp"], "localhost:"+stub.port(),
				"the shared session must carry the one forwarded set")
			release()
		})
	}
}

// binaryNamed maps a launcher name to its built binary.
func (launcher *launcherHarness) binaryNamed(name string) string {
	switch name {
	case "codex-safe":
		return launcher.productBinary
	case "cline-safe":
		return launcher.clineBinary
	default:
		return launcher.agentsBinary
	}
}

// launcherCommand is a short command each launcher accepts after the separator. It needs no credentials,
// exits zero, and prints one line.
func launcherCommand(name string) []string {
	switch name {
	case "codex-safe", "cline-safe":
		return []string{"--version"}
	default:
		return []string{"bash", "-c", "echo joined"}
	}
}
