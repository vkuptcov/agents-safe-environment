package smoke_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
)

// writeOllamaCommonConfig points the tracked common.toml at a host loopback stand-in for Ollama.
func writeOllamaCommonConfig(t *testing.T, worktree, port, mode string) {
	t.Helper()
	directory := filepath.Join(worktree, ".agents-safe")
	require.NoError(t, os.MkdirAll(directory, 0o755), "the project config directory must exist")
	config := fmt.Sprintf("[ollama]\nmode = %q\nurl = \"http://127.0.0.1:%s\"\n", mode, port)
	require.NoError(t, os.WriteFile(filepath.Join(directory, "common.toml"), []byte(config), 0o600),
		"common.toml must be written")
}

func requireClineSmoke(t *testing.T, fixture *smokeFixture) {
	t.Helper()
	if _, err := os.Stat(fixture.launcher.clineBinary); err != nil {
		t.Skip("bin/cline-safe is missing; run make build first")
	}
}

// TestSysboxClineStateHubAndOllama proves the Cline product boundary on a real Sysbox host: the managed
// binary runs from its read-only volume, the requested Ollama endpoint answers at the same loopback
// address, and the container hub keeps its discovery record and databases away from host Cline's.
func TestSysboxClineStateHubAndOllama(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox Cline test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	requireClineSmoke(t, fixture)
	clineHome := filepath.Join(fixture.project.hostHome, ".cline")
	require.NoError(t, os.MkdirAll(clineHome, 0o755), "temporary Cline state must be created")
	ollama := newHostMCPSentinel(t)
	writeOllamaCommonConfig(t, fixture.project.worktree, ollama.port(), "auto")
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	report := filepath.Join(fixture.project.worktree, "ollama.report")
	ready := filepath.Join(fixture.project.worktree, "ollama.ready")
	release := filepath.Join(fixture.project.worktree, "ollama.release")
	hold := fixture.launcher.startBinaryWithFlags(fixture.launcher.agentsBinary, fixture.project.worktree, true,
		[]string{"--ollama-enabled"}, true, nil,
		"bash", "-c", probeMCP(ollama.port()), "bash", report, ready, release)
	fixture.waitForFile(ready, hold)
	require.Equal(t, ollama.response, parseReport(t, report)["result"],
		"the container must reach host Ollama at the address its URL names")

	inspection := fixture.docker.inspectContainer()
	requireMount(t, inspection, clineHome, clineHome, true)
	requireVolumeMount(t, inspection, launcher.ClineInstallationVolume, launcher.ClineInstallationRoot, false)
	require.Equal(t, "127.0.0.1:"+ollama.port(), inspection.Config.Labels["agents-safe.ollama"])
	require.Equal(t, clineHome, inspection.Config.Labels["agents-safe.cline-home"])

	version := fixture.launcher.startBinary(fixture.launcher.clineBinary, fixture.project.worktree, true, nil, "--version")
	version.requireExit(t, "cline-safe version")
	require.Regexp(t, `\d+\.\d+\.\d+`, version.stdout.String(), "cline-safe must run the managed Cline binary")
	require.Contains(t, version.stderr.String(), "Forwarding host Ollama endpoint: 127.0.0.1:"+ollama.port())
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

	fixture.release(release, hold, "Ollama hold command")
	fixture.docker.waitForContainerRemoval()
	requireHostOwnership(t, clineHome)
}

// TestSysboxClineRefusesSessionWithoutOllama proves asymmetric reuse: cline-safe will not join a session
// created without the Ollama forward, and mode = "on" makes every launch order work.
func TestSysboxClineRefusesSessionWithoutOllama(t *testing.T) {
	if os.Getenv(goSmokeEnv) != "1" {
		t.Skipf("set %s=1 to run the real Sysbox Cline test", goSmokeEnv)
	}
	fixture := newSmokeFixture(t)
	requireClineSmoke(t, fixture)
	ollama := newHostMCPSentinel(t)
	writeOllamaCommonConfig(t, fixture.project.worktree, ollama.port(), "auto")
	t.Cleanup(func() { fixture.removeHostMCPSidecars() })

	firstRelease := filepath.Join(fixture.project.worktree, "first.release")
	first := fixture.launcher.start(fixture.project.worktree, "bash", "-c", waitScript, "bash", firstRelease)
	fixture.docker.waitForContainer()
	refused := fixture.launcher.startBinary(fixture.launcher.clineBinary, fixture.project.worktree, true, nil, "--version")
	refused.waitDone(t, "refused cline-safe")
	require.Error(t, refused.err, "cline-safe must refuse a session without the Ollama forward")
	require.Contains(t, refused.stderr.String(), `mode = "on"`, "the refusal must name the fix")
	fixture.release(firstRelease, first, "session without Ollama")
	fixture.docker.waitForContainerRemoval()

	writeOllamaCommonConfig(t, fixture.project.worktree, ollama.port(), "on")
	secondRelease := filepath.Join(fixture.project.worktree, "second.release")
	second := fixture.launcher.start(fixture.project.worktree, "bash", "-c", waitScript, "bash", secondRelease)
	fixture.docker.waitForContainer()
	joined := fixture.launcher.startBinary(fixture.launcher.clineBinary, fixture.project.worktree, true, nil, "--version")
	joined.requireExit(t, "cline-safe joining a mode = on session")
	require.True(t, strings.TrimSpace(joined.stdout.String()) != "", "cline-safe must print its version")
	fixture.release(secondRelease, second, "session with Ollama")
	fixture.docker.waitForContainerRemoval()
}
