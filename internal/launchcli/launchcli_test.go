package launchcli

import (
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
	"github.com/vkuptcov/agents-safe-environment/internal/testutil/configtest"
)

// launchHost is a host with OMP state and one worktree, set up in the environment a launch resolves from.
type launchHost struct {
	home     string
	agentDir string
	root     string
	project  gitproject.Project
}

func newLaunchHost(t *testing.T) launchHost {
	t.Helper()
	base := t.TempDir()
	host := launchHost{
		home:     filepath.Join(base, "home"),
		agentDir: filepath.Join(base, "home", ".omp", "agent"),
		root:     filepath.Join(base, "project"),
	}
	gitDir := filepath.Join(host.root, ".git")
	for _, path := range []string{host.agentDir, gitDir} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The socket-path limit leaves little room for the runtime directory, so it gets a short name of its own.
	runtimeDir, err := os.MkdirTemp("", "asrt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	// A config-less launch probes the Go cache with the go command, whose telemetry may still be writing below the
	// user configuration directory when the test ends; that directory is removed without failing the test.
	configDir, err := os.MkdirTemp("", "ascfg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(configDir) })
	for name, value := range map[string]string{
		"HOME": host.home, "CODEX_HOME": "", "CLAUDE_CONFIG_DIR": "", "XDG_DATA_HOME": "", "XDG_STATE_HOME": "",
		"GIT_CONFIG_GLOBAL": filepath.Join(host.home, ".gitconfig"), "XDG_RUNTIME_DIR": runtimeDir,
		"XDG_CONFIG_HOME": configDir, "OMP_AUTH_ENCRYPT": "false",
	} {
		t.Setenv(name, value)
	}
	host.project = gitproject.Project{
		Branch:       "main",
		RequestedDir: host.root, WorktreeRoot: host.root, PrimaryRoot: host.root, CommonGitDir: gitDir,
	}
	return host
}

func (host launchHost) write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// strataModels is an OMP models.yml whose provider listens on a host loopback port.
const strataModels = "providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n"

func (host launchHost) configPath() string {
	return filepath.Join(host.root, projectenv.Directory, projectenv.ConfigName)
}

func TestResolveConfigSurfacesLayerWarningsWithPersistedConfig(t *testing.T) {
	host := newLaunchHost(t)
	contextPath := filepath.Join(host.root, projectenv.Directory)
	host.write(t, filepath.Join(contextPath, projectenv.CommonConfigName), "[common]\nimage = \"common:image\"\n")
	host.write(t, filepath.Join(contextPath, projectenv.ConfigName), "[common]\nimage = \"local:image\"\n")

	resolved, err := ResolveConfig(host.project, "default:image", launchplan.Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`config.toml overrides common.toml for "common.image"`}
	if resolved.Image != "local:image" || !reflect.DeepEqual(resolved.Warnings, want) {
		t.Fatalf("ResolveConfig() image = %q, warnings = %#v; want local image and %#v",
			resolved.Image, resolved.Warnings, want)
	}
}

// TestResolveConfigFillsOMPGaps: the OMP launch dependencies fill the view's gaps with the OMP port gap, the update's
// proposal over the launch configuration, the worktree .env included.
func TestResolveConfigFillsOMPGaps(t *testing.T) {
	host := newLaunchHost(t)
	host.write(t, host.configPath(), "[common]\nimage = \"local:image\"\n")
	host.write(t, filepath.Join(host.root, ".env"), "OPENAI_BASE_URL=http://localhost:8000/v1\n")

	resolved, err := DependenciesWithGaps(OMPGaps).ResolveConfig(host.project, "default:image", launchplan.Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"OMP configuration names host ports this worktree does not forward: openai = 8000 (.env)"}
	if !reflect.DeepEqual(resolved.Gaps, want) {
		t.Fatalf("ResolveConfig() gaps = %#v, want %#v", resolved.Gaps, want)
	}
}

// TestResolveConfigReportsNoPortGapTheUpdateLeaves: config.toml turns forwarding off and the invocation turns it back
// on. agents-safe init --update extends config.toml, which forwards nothing, so it adds no port; the launch reports
// no port gap either, rather than a Fix line that never clears it.
func TestResolveConfigReportsNoPortGapTheUpdateLeaves(t *testing.T) {
	host := newLaunchHost(t)
	host.write(t, host.configPath(), "[common]\nno_host_ports = true\n")
	host.write(t, filepath.Join(host.agentDir, "models.yml"), strataModels)

	overrides := launchplan.Overrides{NoHostPorts: false, NoHostPortsOverride: true}
	resolved, err := DependenciesWithGaps(OMPGaps).ResolveConfig(host.project, "default:image", overrides)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Options.NoHostPorts || len(resolved.Gaps) != 0 {
		t.Fatalf("ResolveConfig() forwarding off = %t, gaps = %#v; want forwarding on and no gap",
			resolved.Options.NoHostPorts, resolved.Gaps)
	}
	environment, err := launcher.ResolveHostEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	update, err := DetectConfigUpdate(host.project, environment, os.LookupEnv)
	if err != nil || !update.Empty() {
		t.Fatalf("DetectConfigUpdate() = %#v, %v; want an empty update", update, err)
	}
}

// TestLaunchWithoutForwardingReadsNoOMPFile: a launch that forwards nothing reads no OMP file, as the usage text of
// --no-host-ports promises. models.yml is a FIFO, so a read blocks until the test gives up and writes to it.
func TestLaunchWithoutForwardingReadsNoOMPFile(t *testing.T) {
	noHostPorts := launchplan.Overrides{NoHostPorts: true, NoHostPortsOverride: true}
	tests := []struct {
		name      string
		config    func(*testing.T, launchHost)
		overrides launchplan.Overrides
	}{
		{"--no-host-ports", func(t *testing.T, host launchHost) {
			host.write(t, host.configPath(), "[common]\nimage = \"local:image\"\n")
		}, noHostPorts},
		{"--no-host-ports without config.toml", func(*testing.T, launchHost) {}, noHostPorts},
		{"host_mcp_channel omitted", func(t *testing.T, host launchHost) {
			environment, err := launcher.ResolveHostEnvironment()
			if err != nil {
				t.Fatal(err)
			}
			defaults, err := launcher.DefaultProjectConfig(host.project, environment, "test:image")
			if err != nil {
				t.Fatal(err)
			}
			configtest.WriteSnapshot(t, host.root, defaults, "", projectenv.RoleHostMCPChannel)
		}, launchplan.Overrides{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			host := newLaunchHost(t)
			test.config(t, host)
			models := filepath.Join(host.agentDir, "models.yml")
			if err := syscall.Mkfifo(models, 0o600); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := DependenciesWithGaps(OMPGaps).ResolveConfig(host.project, "default:image", test.overrides)
				done <- err
			}()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				// Opening the write end releases the blocked reader, which then sees an empty file.
				if writer, err := os.OpenFile(models, os.O_WRONLY, 0); err == nil {
					_ = writer.Close()
				}
				<-done
				t.Fatal("the launch read models.yml")
			}
		})
	}
}

// TestConfiglessLaunchForwardsOMPPorts: without config.toml a launch uses what agents-safe init would write, so the
// loopback ports OMP configuration names are forwarded, as product MCP endpoints are, and no gap is reported.
func TestConfiglessLaunchForwardsOMPPorts(t *testing.T) {
	host := newLaunchHost(t)
	host.write(t, filepath.Join(host.agentDir, "models.yml"), strataModels)

	resolved, err := DependenciesWithGaps(OMPGaps).ResolveConfig(host.project, "default:image", launchplan.Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"ollama": 11434, "strata": 47831}
	if !reflect.DeepEqual(resolved.ProjectConfig.HostPorts, want) || len(resolved.Gaps) != 0 {
		t.Fatalf("ResolveConfig() host ports = %#v, gaps = %#v; want %#v and no gap",
			resolved.ProjectConfig.HostPorts, resolved.Gaps, want)
	}
}
