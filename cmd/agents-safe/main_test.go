package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launchcli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
	"github.com/vkuptcov/agents-safe-environment/internal/testutil/clitest"
	"github.com/vkuptcov/agents-safe-environment/internal/testutil/configtest"
	"github.com/vkuptcov/agents-safe-environment/internal/testutil/fsperm"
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
	deps.initialize = func(_ context.Context, got gitproject.Project, _ initOptions) (initializationResult, error) {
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
	deps.initialize = func(_ context.Context, _ gitproject.Project, got initOptions) (initializationResult, error) {
		selection = got.Selection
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
		initialize: func(_ context.Context, project gitproject.Project, _ initOptions) (initializationResult, error) {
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
		deps.initialize = func(context.Context, gitproject.Project, initOptions) (initializationResult, error) {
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
	project  gitproject.Project
	host     launcher.HostEnvironment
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
	fixture.project, fixture.host = project, host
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

func (fixture *initFixture) init(t *testing.T, flags ...string) (stdout string, stderr string) {
	t.Helper()
	stdout, stderr, exit := fixture.run(flags...)
	if exit != 0 {
		t.Fatalf("init exit = %d; stderr = %q", exit, stderr)
	}
	return stdout, stderr
}

func (fixture *initFixture) run(flags ...string) (stdout string, stderr string, exit int) {
	out, errOut := new(bytes.Buffer), new(bytes.Buffer)
	args := append([]string{"init", "--host-caches=none"}, flags...)
	exit = run(context.Background(), args, out, errOut, fixture.deps)
	return out.String(), errOut.String(), exit
}

// snapshot writes config.toml as init writes it on a host without the omitted roles, followed by extra.
func (fixture *initFixture) snapshot(t *testing.T, extra string, omitted ...projectenv.MountRole) []byte {
	t.Helper()
	defaults, err := launcher.DefaultProjectConfig(fixture.project, fixture.host, launcher.DefaultImage)
	if err != nil {
		t.Fatal(err)
	}
	return configtest.WriteSnapshot(t, fixture.root, defaults, extra, omitted...)
}

func (fixture *initFixture) readConfig(t *testing.T) []byte {
	t.Helper()
	content, err := os.ReadFile(fixture.configPath())
	if err != nil {
		t.Fatal(err)
	}
	return content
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
	if strings.Contains(stdout, "OMP") || strings.Contains(stdout, "host_ports") ||
		strings.Contains(stdout, "Updates") || stderr != "" {
		t.Fatalf("second run stdout = %q, stderr = %q; want nothing about ports", stdout, stderr)
	}
}

// updatesBlock is the "Updates available" block init prints for an existing config.toml.
func updatesBlock(lines ...string) string {
	return "Updates available for .agents-safe/config.toml:\n  " + strings.Join(lines, "\n  ") +
		"\nRun \"agents-safe init --update\" to apply them.\n"
}

func TestInitReportsAvailablePortsForExistingConfig(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.init(t)
	before := fixture.readConfig(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	stdout, stderr := fixture.init(t)
	want := "Existing config.toml preserved; host cache snapshot unchanged.\n" +
		updatesBlock("host_ports: strata = 47831")
	if !strings.HasSuffix(stdout, want) || stderr != "" {
		t.Fatalf("stdout = %q, stderr = %q; want suffix %q", stdout, stderr, want)
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s\n---\n%s", before, after)
	}
}

// TestInitReportsMissingRoleWithItsPorts: an old snapshot without omp_state on an OMP host is not silent; the role
// and the ports it reveals are reported together.
func TestInitReportsMissingRoleWithItsPorts(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.init(t)
	before := fixture.snapshot(t, "", projectenv.RoleOMPState)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	stdout, stderr := fixture.init(t)
	want := updatesBlock("mount roles: omp_state", "host_ports: strata = 47831")
	if !strings.HasSuffix(stdout, want) || stderr != "" {
		t.Fatalf("stdout = %q, stderr = %q; want suffix %q", stdout, stderr, want)
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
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
	want := updatesBlock("host_ports: strata = 47831; the config.toml section replaces the common.toml [host_ports] " +
		"section, so every launch warns about the override and ports added to common.toml later must be copied here")
	if !strings.HasSuffix(stdout, want) {
		t.Fatalf("stdout = %q, want suffix %q", stdout, want)
	}
}

func TestInitUpdateAppliesRolesAndPorts(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.init(t)
	before := fixture.snapshot(t, "", projectenv.RoleOMPState)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	stdout, stderr := fixture.init(t, "--update")
	want := "Existing common.toml preserved.\n" +
		"Updated .agents-safe/config.toml:\n  mount roles: omp_state\n  host_ports: strata = 47831\n" +
		"The added mounts need a new container: a launch fails on the old one while its sessions run, and a kept " +
		"container must be removed after they end.\n"
	if !strings.HasSuffix(stdout, want) || stderr != "" {
		t.Fatalf("stdout = %q, stderr = %q; want suffix %q", stdout, stderr, want)
	}
	after := fixture.readConfig(t)
	section := "[host_ports]\n  ollama = 11434\n  strata = 47831\n"
	if !bytes.HasPrefix(after, before) || !strings.HasSuffix(string(after), section) {
		t.Fatalf("config.toml = %s, want the old bytes followed by the role and the section", after)
	}
	if got := fixture.loadHostPorts(t); !reflect.DeepEqual(got, map[string]int{"ollama": 11434, "strata": 47831}) {
		t.Fatalf("host_ports = %#v", got)
	}

	stdout, stderr = fixture.init(t, "--update")
	if !strings.HasSuffix(stdout, "Existing common.toml preserved.\n.agents-safe/config.toml is up to date.\n") ||
		stderr != "" {
		t.Fatalf("second run stdout = %q, stderr = %q; want up to date", stdout, stderr)
	}
	if again, _ := fixture.init(t); strings.Contains(again, "Updates") {
		t.Fatalf("plain init after the update stdout = %q, want no updates", again)
	}
}

func TestInitUpdateOfPortsOnlySaysNothingAboutSessions(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.init(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	stdout, _ := fixture.init(t, "--update")
	if want := "Updated .agents-safe/config.toml:\n  host_ports: strata = 47831\n"; !strings.HasSuffix(stdout, want) {
		t.Fatalf("stdout = %q, want suffix %q", stdout, want)
	}
}

func TestInitUpdateRefusesInlineValueAndPrintsBlocks(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.init(t)
	before := append([]byte("host_ports = { web = 8080 }\n"), fixture.snapshot(t, "", projectenv.RoleOMPState)...)
	fixture.write(t, fixture.configPath(), string(before))
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	_, stderr, exit := fixture.run("--update")
	if exit != 1 {
		t.Fatalf("exit = %d, want 1", exit)
	}
	for _, want := range []string{
		"agents-safe init: cannot update .agents-safe/config.toml: ", "[[common.mounts]]", `role = "omp_state"`,
		"strata = 47831",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
	}
}

// TestInitUpdateInUnwritableDirectoryReportsThePermission: an unwritable .agents-safe on the host is a permission
// problem, not a session, so the error is the plain cause without the host hint. The hint for a read-only file
// system is covered by TestInitUpdateNamesTheHostOnReadOnlyFileSystem.
func TestInitUpdateInUnwritableDirectoryReportsThePermission(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		missing string
		want    string
	}{
		"config.toml":                  {want: "cannot update .agents-safe/config.toml: "},
		"missing auxiliary file first": {missing: projectenv.DockerfileSampleName, want: "Dockerfile.sample"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fixture := newInitFixture(t)
			fixture.init(t)
			fixture.snapshot(t, "", projectenv.RoleOMPState)
			dir := filepath.Join(fixture.root, projectenv.Directory)
			if test.missing != "" {
				if err := os.Remove(filepath.Join(dir, test.missing)); err != nil {
					t.Fatal(err)
				}
			}
			fsperm.MakeReadOnly(t, dir)
			_, stderr, exit := fixture.run("--update")
			if exit != 1 || !strings.Contains(stderr, test.want) || !strings.Contains(stderr, "permission denied") ||
				strings.Contains(stderr, "on the host") {
				t.Fatalf("exit = %d, stderr = %q; want 1 and the plain cause naming %q", exit, stderr, test.want)
			}
		})
	}
}

// TestInitUpdateNamesTheHostOnReadOnlyFileSystem: inside a session a write of init fails with EROFS. Under --update
// the error of either writer says to run the update on the host; plain init reports the plain cause. Not parallel: it
// replaces the package's writers, and the parallel tests run only after it has restored them.
func TestInitUpdateNamesTheHostOnReadOnlyFileSystem(t *testing.T) {
	const hint = `; run "agents-safe init --update" on the host`
	readOnly := func(path string) error { return &fs.PathError{Op: "open", Path: path, Err: syscall.EROFS} }
	lazyFails := func(root string, _, _ func() (projectenv.ProjectConfig, error)) (projectenv.Initialization, error) {
		return projectenv.Initialization{}, readOnly(filepath.Join(root, projectenv.Directory, "Dockerfile.sample"))
	}
	applyFails := func(launchcli.ConfigUpdate) error {
		return readOnly(filepath.Join(projectenv.Directory, projectenv.ConfigName))
	}
	for name, test := range map[string]struct {
		replace func(t *testing.T)
		update  bool
		want    string
	}{
		"creating a file": {
			replace: func(t *testing.T) { replaceWriter(t, &initializeLazy, lazyFails) },
			update:  true,
			want:    "cannot update .agents-safe/Dockerfile.sample: open ",
		},
		"creating a file without --update": {
			replace: func(t *testing.T) { replaceWriter(t, &initializeLazy, lazyFails) },
			want:    "open ",
		},
		"checking the directory": {
			replace: func(t *testing.T) {
				replaceWriter(t, &checkUpdateTarget, func(root string) error {
					return &fs.PathError{Op: "access", Path: filepath.Join(root, projectenv.Directory), Err: syscall.EROFS}
				})
			},
			update: true,
			want:   "cannot update .agents-safe: access ",
		},
		"applying the update": {
			replace: func(t *testing.T) { replaceWriter(t, &applyConfigUpdate, applyFails) },
			update:  true,
			want:    "cannot update .agents-safe/config.toml: open ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newInitFixture(t)
			fixture.init(t)
			test.replace(t)
			flags := []string{}
			if test.update {
				flags = append(flags, "--update")
			}
			_, stderr, exit := fixture.run(flags...)
			if exit != 1 || !strings.HasPrefix(stderr, "agents-safe init: "+test.want) ||
				!strings.Contains(stderr, "read-only file system") || strings.HasSuffix(stderr, hint+"\n") != test.update {
				t.Fatalf("exit = %d, stderr = %q; want 1 and %q, with the host hint only under --update", exit,
					stderr, test.want)
			}
		})
	}
}

// replaceWriter sets *writer to replacement for the rest of the test.
func replaceWriter[T any](t *testing.T, writer *T, replacement T) {
	t.Helper()
	saved := *writer
	*writer = replacement
	t.Cleanup(func() { *writer = saved })
}

// TestInitReportsRoleThatCannotBeAdded: a role whose addition a launch rejects is not offered; plain init and
// --update both say why, and --update does not call the file up to date.
func TestInitReportsRoleThatCannotBeAdded(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.init(t)
	before := fixture.snapshot(t, "", projectenv.RoleOMPState)
	fixture.write(t, filepath.Join(fixture.agentDir, "mcp.json"), "{not json")
	dropped := `mount role "omp_state" cannot be added: parse OMP MCP configuration "~/.omp/agent/mcp.json": `
	stdout, _ := fixture.init(t)
	if !strings.Contains(stdout, dropped) || strings.Contains(stdout, "Updates available") {
		t.Fatalf("plain init stdout = %q, want %q and no updates", stdout, dropped)
	}
	stdout, _ = fixture.init(t, "--update")
	if !strings.Contains(stdout, dropped) || strings.Contains(stdout, "up to date") ||
		strings.Contains(stdout, "Updated") {
		t.Fatalf("--update stdout = %q, want %q and nothing else", stdout, dropped)
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
	}
}

// TestInitUpdateFailsWhenTheCurrentConfigurationFailsALaunch: port discovery skipped because the current
// [host_ports] fails a new session is a configuration a launch rejects, so --update fails with the cause.
func TestInitUpdateFailsWhenTheCurrentConfigurationFailsALaunch(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.init(t)
	before := fixture.snapshot(t, "\n[host_ports]\nweb = 9001\n")
	fixture.write(t, filepath.Join(fixture.agentDir, "mcp.json"),
		`{"mcpServers": {"s0": {"url": "http://127.0.0.1:9001/mcp"}}}`)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	stdout, stderr, exit := fixture.run("--update")
	want := "agents-safe init: cannot update .agents-safe/config.toml: host endpoints omp:s0 (127.0.0.1:9001) and " +
		"host_ports:web (localhost:9001) both need container listener 127.0.0.1:9001"
	if exit != 1 || !strings.HasPrefix(stderr, want) || strings.Contains(stdout, "up to date") {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q; want 1 and %q", exit, stdout, stderr, want)
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
	}
}

// TestInitUpdateAfterHidingSkipIsNotUpToDate: a skip that hid a port, for a reason other than a configuration a
// launch rejects, is the result; "up to date" would contradict it.
func TestInitUpdateAfterHidingSkipIsNotUpToDate(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.init(t)
	fixture.deps.initialize = initializer(
		func() (launcher.HostEnvironment, error) { return fixture.host, nil },
		func(string) (string, bool) { return "", false },
	)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	stdout, _ := fixture.init(t, "--update")
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "OMP host port discovery skipped: XDG_RUNTIME_DIR") ||
		lines[len(lines)-2] != "Existing common.toml preserved." {
		t.Fatalf("stdout = %q, want the skip line as the result", stdout)
	}
}

// TestInitUpdateWithoutConfigIsPlainInit: a config.toml the update creates already holds everything.
func TestInitUpdateWithoutConfigIsPlainInit(t *testing.T) {
	t.Parallel()
	fixture := newInitFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  strata:\n    baseUrl: http://127.0.0.1:47831/v1\n")
	stdout, _ := fixture.init(t, "--update")
	want := "Host ports from OMP configuration: strata = 47831 (~/.omp/agent/models.yml)\n"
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

func showDependencies(report launcher.SessionReport, err error) commandDependencies {
	deps := testCommandDependencies(&clitest.RecordingLauncher{})
	deps.showSession = func(context.Context, gitproject.Project) (launcher.SessionReport, error) {
		return report, err
	}
	return deps
}

func runShowCommand(t *testing.T, args []string, deps commandDependencies) (int, string, string) {
	t.Helper()
	stdout, stderr := new(bytes.Buffer), new(bytes.Buffer)
	exit := run(context.Background(), append([]string{"show"}, args...), stdout, stderr, deps)
	return exit, stdout.String(), stderr.String()
}

func TestShowAbsentSessionPrintsOnlySessionLine(t *testing.T) {
	t.Parallel()
	exit, stdout, _ := runShowCommand(t, nil, showDependencies(
		launcher.SessionReport{Container: "agents-safe-k", State: "absent"}, nil))
	if exit != 0 || stdout != "Session:  agents-safe-k  absent\n" {
		t.Fatalf("exit = %d, stdout = %q", exit, stdout)
	}
}

func TestShowRunningSessionPrintsServices(t *testing.T) {
	t.Parallel()
	exit, stdout, _ := runShowCommand(t, nil, showDependencies(launcher.SessionReport{
		Container: "agents-safe-k", State: "running", Address: "172.17.0.3",
		Services: []launcher.SessionService{
			{Protocol: "tcp", Port: 5432, Owner: "postgres"},
			{Protocol: "tcp", Port: 8080, Owner: "web-1", Nested: true},
			{Protocol: "udp", Port: 8125},
		},
	}, nil))
	want := "Session:  agents-safe-k  running\n" +
		"Address:  172.17.0.3\n" +
		"\n" +
		"Services:\n" +
		"  tcp  172.17.0.3:5432  postgres\n" +
		"  tcp  172.17.0.3:8080  web-1 (nested container)\n" +
		"  udp  172.17.0.3:8125  -\n"
	if exit != 0 || stdout != want {
		t.Fatalf("exit = %d, stdout = %q, want %q", exit, stdout, want)
	}
}

func TestShowRunningSessionWithoutServices(t *testing.T) {
	t.Parallel()
	exit, stdout, _ := runShowCommand(t, nil, showDependencies(launcher.SessionReport{
		Container: "agents-safe-k", State: "running", Address: "172.17.0.3",
	}, nil))
	want := "Session:  agents-safe-k  running\nAddress:  172.17.0.3\n\nServices: none\n"
	if exit != 0 || stdout != want {
		t.Fatalf("exit = %d, stdout = %q, want %q", exit, stdout, want)
	}
}

func TestShowStoppedSessionPrintsOnlySessionLine(t *testing.T) {
	t.Parallel()
	exit, stdout, _ := runShowCommand(t, nil, showDependencies(
		launcher.SessionReport{Container: "agents-safe-k", State: "exited"}, nil))
	if exit != 0 || stdout != "Session:  agents-safe-k  exited\n" {
		t.Fatalf("exit = %d, stdout = %q", exit, stdout)
	}
}

func TestShowHelpPrintsUsage(t *testing.T) {
	t.Parallel()
	deps := showDependencies(launcher.SessionReport{}, errors.New("must not run"))
	exit, stdout, _ := runShowCommand(t, []string{"--help"}, deps)
	if exit != 0 || !strings.Contains(stdout, "Usage: agents-safe show") {
		t.Fatalf("exit = %d, stdout = %q", exit, stdout)
	}
}

func TestShowRejectsArgumentsAndUnknownFlags(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"unexpected"}, {"--bogus"}} {
		deps := showDependencies(launcher.SessionReport{}, errors.New("must not run"))
		exit, _, stderr := runShowCommand(t, args, deps)
		if exit != 2 || !strings.Contains(stderr, "Usage: agents-safe show") {
			t.Fatalf("%v: exit = %d, stderr = %q", args, exit, stderr)
		}
	}
}

func TestShowReportsErrors(t *testing.T) {
	t.Parallel()
	exit, _, stderr := runShowCommand(t, nil, showDependencies(launcher.SessionReport{}, errors.New("docker down")))
	if exit != 1 || stderr != "agents-safe show: docker down\n" {
		t.Fatalf("exit = %d, stderr = %q", exit, stderr)
	}
	deps := showDependencies(launcher.SessionReport{}, nil)
	deps.discover = func(context.Context, string) (gitproject.Project, error) {
		return gitproject.Project{}, errors.New("not a repository")
	}
	exit, _, stderr = runShowCommand(t, nil, deps)
	if exit != 1 || stderr != "agents-safe show: not a repository\n" {
		t.Fatalf("exit = %d, stderr = %q", exit, stderr)
	}
}

func TestDoubleDashShowExecsContainerCommand(t *testing.T) {
	t.Parallel()
	recording := &clitest.RecordingLauncher{}
	deps := testCommandDependencies(recording)
	deps.showSession = func(context.Context, gitproject.Project) (launcher.SessionReport, error) {
		panic("show must not run")
	}
	if exit := run(context.Background(), []string{"--", "show"}, new(bytes.Buffer), new(bytes.Buffer), deps); exit != 0 {
		t.Fatalf("run() = %d", exit)
	}
	if !reflect.DeepEqual(recording.Command, []string{"show"}) {
		t.Fatalf("command = %#v", recording.Command)
	}
}
