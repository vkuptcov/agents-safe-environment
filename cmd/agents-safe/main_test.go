package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launchcli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
	"github.com/vkuptcov/agents-safe-environment/internal/testutil/clitest"
)

func TestConfigRequiresCommandBeforeProjectResolution(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	if exit := cli.Run(context.Background(), config(), nil, new(bytes.Buffer), stderr, clitest.PanicDependencies()); exit != 2 {
		t.Fatalf("Run() = %d", exit)
	}
	if !strings.Contains(stderr.String(), "command is required") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunForwardsAgentsCommand(t *testing.T) {
	t.Parallel()
	recording := &clitest.RecordingLauncher{}
	deps := testCommandDependencies(recording)
	if exit := run(context.Background(), []string{"--image", "test:image", "--force-exec", "echo", "safe"},
		new(bytes.Buffer), new(bytes.Buffer), deps); exit != 0 {
		t.Fatalf("run() = %d", exit)
	}
	if !reflect.DeepEqual(recording.Command, []string{"echo", "safe"}) {
		t.Fatalf("command = %#v", recording.Command)
	}
	if recording.Image != "configured:image" || !recording.Options.ImageOverride || !recording.Options.ForceExec {
		t.Fatalf("launch image/options = %q, %#v", recording.Image, recording.Options)
	}
}

func TestRunRejectsMissingCommandBeforeConstructingLauncher(t *testing.T) {
	t.Parallel()
	deps := testCommandDependencies(&clitest.RecordingLauncher{})
	deps.newLauncher = func(string) (cli.Launcher, error) { panic("launcher must not be constructed") }
	if exit := run(context.Background(), nil, new(bytes.Buffer), new(bytes.Buffer), deps); exit != 2 {
		t.Fatalf("run() = %d, want 2", exit)
	}
}

func TestRunInitInitializesWithoutConstructingLauncher(t *testing.T) {
	t.Parallel()
	project := gitproject.Project{RequestedDir: "/project/nested", WorktreeRoot: "/project"}
	deps := testCommandDependencies(&clitest.RecordingLauncher{})
	deps.discover = func(context.Context, string) (gitproject.Project, error) { return project, nil }
	var initialized gitproject.Project
	deps.initialize = func(_ context.Context, got gitproject.Project, _ launchcli.HostCacheSelection) (initializationResult, error) {
		initialized = got
		return initializationResult{Initialization: projectenv.Initialization{
			Path: "/project/.agents-safe", CreatedCommon: true, CreatedConfig: true,
		}}, nil
	}
	deps.newLauncher = func(string) (cli.Launcher, error) { panic("launcher must not be constructed") }
	stdout := new(bytes.Buffer)
	if exit := run(context.Background(), []string{"init"}, stdout, new(bytes.Buffer), deps); exit != 0 {
		t.Fatalf("run() = %d", exit)
	}
	if initialized != project || !strings.Contains(stdout.String(), "Initialized /project/.agents-safe") {
		t.Fatalf("initialized = %#v; stdout = %q", initialized, stdout.String())
	}
}

func TestRunInitPassesUVSelectionToInitializer(t *testing.T) {
	t.Parallel()
	deps := testCommandDependencies(&clitest.RecordingLauncher{})
	var selection launchcli.HostCacheSelection
	deps.initialize = func(_ context.Context, _ gitproject.Project, got launchcli.HostCacheSelection) (initializationResult, error) {
		selection = got
		return initializationResult{Initialization: projectenv.Initialization{
			Path: "/project/.agents-safe", CreatedCommon: true, CreatedConfig: true,
		}}, nil
	}
	if exit := run(context.Background(), []string{"init", "--host-caches=uv"}, new(bytes.Buffer), new(bytes.Buffer), deps); exit != 0 {
		t.Fatalf("run() = %d", exit)
	}
	want := launchcli.HostCacheSelection{Kinds: []projectenv.DependencyCacheKind{projectenv.DependencyCacheUV}}
	if !reflect.DeepEqual(selection, want) {
		t.Fatalf("selection = %#v, want %#v", selection, want)
	}
}

func TestRunInitRejectsArgumentsBeforeDiscovery(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	if exit := run(context.Background(), []string{"init", "unexpected"}, new(bytes.Buffer), stderr,
		testCommandDependencies(&clitest.RecordingLauncher{})); exit != 2 {
		t.Fatalf("run() = %d", exit)
	}
	if !strings.Contains(stderr.String(), "positional arguments are not supported") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunInitRejectsInvalidHostCachesBeforeDiscovery(t *testing.T) {
	t.Parallel()
	deps := testCommandDependencies(&clitest.RecordingLauncher{})
	deps.discover = func(context.Context, string) (gitproject.Project, error) {
		panic("discovery must not run")
	}
	stderr := new(bytes.Buffer)
	if exit := run(context.Background(), []string{"init", "--host-caches=maven"}, new(bytes.Buffer), stderr, deps); exit != 2 {
		t.Fatalf("run() = %d", exit)
	}
	if !strings.Contains(stderr.String(), "--host-caches accepts only") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func testCommandDependencies(launcher cli.Launcher) commandDependencies {
	return commandDependencies{
		discover: func(context.Context, string) (gitproject.Project, error) {
			return gitproject.Project{RequestedDir: "/project", WorktreeRoot: "/project"}, nil
		},
		resolveConfig: func(
			_ gitproject.Project,
			_ string,
			overrides launchplan.Overrides,
		) (cli.ResolvedConfig, error) {
			return cli.ResolvedConfig{
				Plan:          launchplan.Plan{ProjectRoot: "/project", WorkingDir: "/project"},
				Image:         "configured:image",
				Options:       launchplan.Options{ImageOverride: overrides.ImageOverride, NoHostPorts: overrides.NoHostPorts},
				ProjectConfig: projectenv.ProjectConfig{Codex: projectenv.ProductConfig{Arguments: []string{"unused"}}},
			}, nil
		},
		initialize: func(_ context.Context, project gitproject.Project, _ launchcli.HostCacheSelection) (initializationResult, error) {
			if project.WorktreeRoot == "" {
				return initializationResult{}, errors.New("missing worktree")
			}
			return initializationResult{Initialization: projectenv.Initialization{
				Path: "/project/.agents-safe", CreatedCommon: true, CreatedConfig: true,
			}}, nil
		},
		newLauncher: func(string) (cli.Launcher, error) { return launcher, nil },
	}
}

func TestRunInitReportsEachConfigFile(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		result initializationResult
		want   []string
	}{
		{
			result: initializationResult{Initialization: projectenv.Initialization{Path: "/p", CreatedCommon: true}},
			want:   []string{"Created common.toml", "Existing config.toml preserved"},
		},
		{
			result: initializationResult{Initialization: projectenv.Initialization{Path: "/p", CreatedConfig: true}},
			want:   []string{"Existing common.toml preserved", "No existing shared read-write host dependency caches"},
		},
	} {
		deps := testCommandDependencies(&clitest.RecordingLauncher{})
		deps.initialize = func(context.Context, gitproject.Project, launchcli.HostCacheSelection) (initializationResult, error) {
			return test.result, nil
		}
		stdout := new(bytes.Buffer)
		if exit := run(context.Background(), []string{"init"}, stdout, new(bytes.Buffer), deps); exit != 0 {
			t.Fatalf("run() = %d", exit)
		}
		for _, want := range test.want {
			if !strings.Contains(stdout.String(), want) {
				t.Fatalf("stdout = %q, want %q", stdout.String(), want)
			}
		}
	}
}

// initFixture is a worktree and a host with OMP state and a usable runtime directory, driven through the production
// initializer.
type initFixture struct {
	home     string
	agentDir string
	root     string
	deps     commandDependencies
}

func newInitFixture(t *testing.T) *initFixture {
	t.Helper()
	base := t.TempDir()
	fixture := &initFixture{
		home:     filepath.Join(base, "home"),
		agentDir: filepath.Join(base, "home", ".omp", "agent"),
		root:     filepath.Join(base, "project"),
	}
	gitDir := filepath.Join(fixture.root, ".git")
	for _, dir := range []string{fixture.agentDir, gitDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runtimeDir, err := os.MkdirTemp("", "asrt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	project := gitproject.Project{
		Branch:       "main",
		RequestedDir: fixture.root, WorktreeRoot: fixture.root, PrimaryRoot: fixture.root, CommonGitDir: gitDir,
	}
	host := launcher.HostEnvironment{HomeDir: fixture.home, OMPAgentDir: fixture.agentDir}
	fixture.deps = testCommandDependencies(&clitest.RecordingLauncher{})
	fixture.deps.discover = func(context.Context, string) (gitproject.Project, error) { return project, nil }
	fixture.deps.initialize = initializer(
		func() (launcher.HostEnvironment, error) { return host, nil },
		func(name string) (string, bool) {
			if name == "XDG_RUNTIME_DIR" {
				return runtimeDir, true
			}
			return "", false
		},
	)
	return fixture
}

func (fixture *initFixture) write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (fixture *initFixture) init(t *testing.T) (stdout string, stderr string) {
	t.Helper()
	out, errOut := new(bytes.Buffer), new(bytes.Buffer)
	if exit := run(context.Background(), []string{"init", "--host-caches=none"}, out, errOut, fixture.deps); exit != 0 {
		t.Fatalf("init exit = %d; stderr = %q", exit, errOut.String())
	}
	return out.String(), errOut.String()
}

func (fixture *initFixture) configPath() string {
	return filepath.Join(fixture.root, projectenv.Directory, projectenv.ConfigName)
}

func (fixture *initFixture) loadHostPorts(t *testing.T) map[string]int {
	t.Helper()
	config, _, err := projectenv.LoadLayers(fixture.root, projectenv.ProjectConfig{
		Common: projectenv.CommonConfig{PortableCommonConfig: projectenv.PortableCommonConfig{
			DockerStorage: projectenv.DefaultDockerStorage, Image: "x",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return config.HostPorts
}

func TestInitWritesDiscoveredHostPorts(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n    api: openai-completions\n")
	fixture.write(t, filepath.Join(fixture.root, ".env"), "OPENAI_BASE_URL=http://localhost:5001/v1\n")
	stdout, stderr := fixture.init(t)
	line := "Host ports from OMP configuration: strata = 47831 (~/.omp/agent/models.yml), openai = 5001 (.env)\n"
	if !strings.Contains(stdout, line) || stderr != "" {
		t.Fatalf("stdout = %q, stderr = %q; want %q", stdout, stderr, line)
	}
	want := map[string]int{"ollama": 11434, "strata": 47831, "openai": 5001}
	if got := fixture.loadHostPorts(t); !reflect.DeepEqual(got, want) {
		t.Fatalf("written host_ports = %#v, want %#v", got, want)
	}
}

func TestInitWritesNoSectionWhenNothingIsNew(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	stdout, stderr := fixture.init(t)
	if strings.Contains(stdout, "OMP") || stderr != "" {
		t.Fatalf("stdout = %q, stderr = %q; want nothing about ports", stdout, stderr)
	}
	if got := fixture.loadHostPorts(t); got != nil {
		t.Fatalf("written host_ports = %#v, want no section", got)
	}
}

// TestInitTwiceIsQuiet: the second run finds the proposed section already in config.toml and says nothing about
// ports.
func TestInitTwiceIsQuiet(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	if stdout, _ := fixture.init(t); !strings.Contains(stdout, "Host ports from OMP configuration") {
		t.Fatalf("first run stdout = %q, want the added ports", stdout)
	}
	stdout, stderr := fixture.init(t)
	if strings.Contains(stdout, "OMP") || strings.Contains(stdout, "host_ports") || stderr != "" {
		t.Fatalf("second run stdout = %q, stderr = %q; want nothing about ports", stdout, stderr)
	}
}

func TestInitPrintsSectionForExistingConfig(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.init(t)
	before, err := os.ReadFile(fixture.configPath())
	if err != nil {
		t.Fatal(err)
	}
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	stdout, stderr := fixture.init(t)
	want := "OMP configuration names host ports that this worktree does not forward.\n" +
		"Replace the [host_ports] section of .agents-safe/config.toml with:\n\n" +
		"[host_ports]\nollama = 11434\nstrata = 47831\n"
	if !strings.HasSuffix(stdout, want) || stderr != "" {
		t.Fatalf("stdout = %q, stderr = %q; want suffix %q", stdout, stderr, want)
	}
	after, err := os.ReadFile(fixture.configPath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s\n---\n%s", before, after)
	}
}

func TestInitNotesCommonSectionOverride(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.init(t)
	fixture.write(t, filepath.Join(fixture.root, projectenv.Directory, projectenv.CommonConfigName),
		"[host_ports]\nweb = 8080\n")
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://localhost:47831/v1\n")
	stdout, _ := fixture.init(t)
	want := "Add this section to .agents-safe/config.toml; it replaces the common.toml [host_ports] section, so " +
		"every launch warns about the override and ports added to common.toml later must be copied here:\n\n" +
		"[host_ports]\nstrata = 47831\nweb = 8080\n"
	if !strings.HasSuffix(stdout, want) {
		t.Fatalf("stdout = %q, want suffix %q", stdout, want)
	}
}

func TestInitReportsSkippedDiscoveryAndWarnings(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), "providers: [unclosed\n")
	stdout, stderr := fixture.init(t)
	if !strings.HasPrefix(stderr, "agents-safe init: warning: ~/.omp/agent/models.yml ") {
		t.Fatalf("stderr = %q, want a warning naming models.yml", stderr)
	}
	if strings.Contains(stdout, "skipped") {
		t.Fatalf("stdout = %q, want no skip", stdout)
	}

	skipped := newInitFixture(t)
	skipped.write(t, filepath.Join(skipped.agentDir, "mcp.json"), "{not json")
	skipped.write(t, filepath.Join(skipped.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	stdout, _ = skipped.init(t)
	if !strings.Contains(stdout, "OMP host port discovery skipped: ") || !strings.Contains(stdout, "mcp.json") {
		t.Fatalf("stdout = %q, want a skip naming mcp.json", stdout)
	}
	again, _ := skipped.init(t)
	if !strings.Contains(again, "OMP host port discovery skipped: ") {
		t.Fatalf("existing config stdout = %q, want the skip", again)
	}
}

func TestInitWritesSectionOverCommonAndSaysSo(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.write(t, filepath.Join(fixture.root, projectenv.Directory, projectenv.CommonConfigName),
		"[host_ports]\nweb = 8080\n")
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://localhost:47831/v1\n")
	stdout, _ := fixture.init(t)
	want := "Host ports from OMP configuration: strata = 47831 (~/.omp/agent/models.yml)\n" +
		"The config.toml [host_ports] section replaces the common.toml [host_ports] section, so every launch " +
		"warns about the override and ports added to common.toml later must be copied here.\n"
	if !strings.HasSuffix(stdout, want) {
		t.Fatalf("stdout = %q, want suffix %q", stdout, want)
	}
	written := map[string]int{"web": 8080, "strata": 47831}
	if got := fixture.loadHostPorts(t); !reflect.DeepEqual(got, written) {
		t.Fatalf("written host_ports = %#v, want %#v", got, written)
	}
}

// TestInitIsSilentAboutSkippedDiscoveryThatHidNothing: a skip is reported only when OMP names a port the worktree does
// not forward.
func TestInitIsSilentAboutSkippedDiscoveryThatHidNothing(t *testing.T) {
	t.Parallel()
	noCandidates := newInitFixture(t)
	noCandidates.write(t, filepath.Join(noCandidates.agentDir, "mcp.json"), "{not json")
	if stdout, _ := noCandidates.init(t); strings.Contains(stdout, "OMP") {
		t.Fatalf("no OMP ports: stdout = %q, want no skip line", stdout)
	}

	forwarded := newInitFixture(t)
	forwarded.write(t, filepath.Join(forwarded.agentDir, "mcp.json"), "{not json")
	forwarded.write(t, filepath.Join(forwarded.agentDir, "models.yml"),
		"providers:\n  ollama:\n    baseUrl: http://localhost:11434/v1\n")
	if stdout, _ := forwarded.init(t); strings.Contains(stdout, "OMP") {
		t.Fatalf("forwarded port: stdout = %q, want no skip line", stdout)
	}

	noOMP := newInitFixture(t)
	noOMP.deps.initialize = initializer(
		func() (launcher.HostEnvironment, error) { return launcher.HostEnvironment{HomeDir: noOMP.home}, nil },
		func(string) (string, bool) { return "", false },
	)
	if stdout, _ := noOMP.init(t); strings.Contains(stdout, "OMP") {
		t.Fatalf("no OMP agent dir: stdout = %q, want no skip line", stdout)
	}
}
