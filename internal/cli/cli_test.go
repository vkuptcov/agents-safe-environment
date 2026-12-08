package cli_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
	"github.com/vkuptcov/agents-safe-environment/internal/testutil/clitest"
)

func TestRunHelpAndUsageErrorsAvoidResolution(t *testing.T) {
	t.Parallel()
	config := testConfig()
	if exit := cli.Run(context.Background(), config, []string{"--help"}, new(bytes.Buffer), new(bytes.Buffer), clitest.PanicDependencies()); exit != 0 {
		t.Fatalf("help exit = %d, want 0", exit)
	}
	stderr := new(bytes.Buffer)
	if exit := cli.Run(context.Background(), config, nil, new(bytes.Buffer), stderr, clitest.PanicDependencies()); exit != 2 {
		t.Fatalf("missing command exit = %d, want 2", exit)
	}
	if !strings.Contains(stderr.String(), "command is required") {
		t.Fatalf("stderr = %q, want usage error", stderr.String())
	}
}

func TestRunResolvesExplicitFlagsBeforeLaunch(t *testing.T) {
	t.Parallel()
	project := gitproject.Project{RequestedDir: "/project/nested", WorktreeRoot: "/project"}
	launcher := &clitest.RecordingLauncher{}
	var gotOverrides launchplan.Overrides
	var gotDefaultImage string
	var gotHostHome string
	exit := cli.Run(context.Background(), testConfig(),
		[]string{"--project", "/project/nested", "--image", "override:image", "--no-host-ports=false",
			"--use-host-python-venv", "--keep-container", "--docker-storage=shared", "--force-exec", "cmd"},
		new(bytes.Buffer), new(bytes.Buffer), cli.Dependencies{
			Discover: func(_ context.Context, path string) (gitproject.Project, error) {
				if path != "/project/nested" {
					t.Errorf("path = %q", path)
				}
				return project, nil
			},
			ResolveConfig: func(
				gotProject gitproject.Project,
				defaultImage string,
				overrides launchplan.Overrides,
			) (cli.ResolvedConfig, error) {
				if gotProject != project {
					t.Errorf("project = %#v, want %#v", gotProject, project)
				}
				gotDefaultImage = defaultImage
				gotOverrides = overrides
				return testResolvedConfig(), nil
			},
			NewLauncher: func(hostHome string) (cli.Launcher, error) {
				gotHostHome = hostHome
				return launcher, nil
			},
		})
	if exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	if want := (launchplan.Overrides{
		Image: "override:image", ImageOverride: true, NoHostPortsOverride: true,
		UseHostPythonVenv: true, UseHostPythonVenvOverride: true,
		KeepContainer: true, KeepContainerOverride: true,
		DockerStorage: "shared", DockerStorageOverride: true,
	}); gotOverrides != want {
		t.Fatalf("overrides = %#v, want %#v", gotOverrides, want)
	}
	if gotDefaultImage != "default:image" {
		t.Fatalf("default image = %q, want config default", gotDefaultImage)
	}
	if gotHostHome != "/home/test" {
		t.Fatalf("launcher host home = %q, want resolved host home", gotHostHome)
	}
	if !reflect.DeepEqual(launcher.Command, []string{"configured", "cmd"}) {
		t.Fatalf("command = %#v", launcher.Command)
	}
	if launcher.Image != "resolved:image" || !launcher.Options.NoHostPorts || !launcher.Options.ForceExec {
		t.Fatalf("launch = image %q, options %#v", launcher.Image, launcher.Options)
	}
}

func TestRunReportsResolutionFailureAndWarnings(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	deps := cli.Dependencies{
		Discover: func(context.Context, string) (gitproject.Project, error) { return gitproject.Project{}, nil },
		ResolveConfig: func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
			return cli.ResolvedConfig{}, errors.New("bad config")
		},
		NewLauncher: func(string) (cli.Launcher, error) {
			return &clitest.RecordingLauncher{PanicOnLaunch: true}, nil
		},
	}
	if exit := cli.Run(context.Background(), testConfig(), []string{"cmd"}, new(bytes.Buffer), stderr, deps); exit != 1 {
		t.Fatalf("Run() = %d", exit)
	}
	if !strings.Contains(stderr.String(), "bad config") {
		t.Fatalf("stderr = %q", stderr.String())
	}

	stderr.Reset()
	deps.ResolveConfig = func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
		resolved := testResolvedConfig()
		resolved.Degradations = []launchplan.Degradation{{Role: "personal_skills"}}
		return resolved, nil
	}
	deps.NewLauncher = func(string) (cli.Launcher, error) { return &clitest.RecordingLauncher{}, nil }
	if exit := cli.Run(context.Background(), testConfig(), []string{"cmd"}, new(bytes.Buffer), stderr, deps); exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	if !strings.Contains(stderr.String(), "personal skills are unavailable") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunPrintsDegradationsInStableRoleOrder(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	deps := dependenciesFor(&clitest.RecordingLauncher{})
	deps.ResolveConfig = func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
		resolved := testResolvedConfig()
		resolved.Degradations = []launchplan.Degradation{
			{Role: "host_git_config"},
			{Role: "codex_home"},
			{Role: "personal_skills"},
			{Role: "host_mcp_channel"},
		}
		return resolved, nil
	}
	if exit := cli.Run(context.Background(), testConfig(), []string{"cmd"}, new(bytes.Buffer), stderr, deps); exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	got := stderr.String()
	last := -1
	for _, fragment := range []string{"host Git identity", "host Codex state", "personal skills", "host MCP"} {
		index := strings.Index(got, fragment)
		if index < 0 || index < last {
			t.Fatalf("warnings = %q, want stable order containing %q", got, fragment)
		}
		last = index
	}
}

func TestRunConstructsLauncherOnlyAfterResolution(t *testing.T) {
	t.Parallel()
	constructed := false
	deps := cli.Dependencies{
		Discover: func(context.Context, string) (gitproject.Project, error) { return gitproject.Project{}, nil },
		ResolveConfig: func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
			return cli.ResolvedConfig{}, errors.New("bad config")
		},
		NewLauncher: func(string) (cli.Launcher, error) {
			constructed = true
			return &clitest.RecordingLauncher{}, nil
		},
	}
	if exit := cli.Run(context.Background(), testConfig(), []string{"cmd"}, new(bytes.Buffer), new(bytes.Buffer), deps); exit != 1 {
		t.Fatalf("Run() = %d", exit)
	}
	if constructed {
		t.Fatal("Run() constructed launcher after configuration resolution failed")
	}
}

func TestRunRejectsMissingLauncherDependency(t *testing.T) {
	t.Parallel()
	tests := map[string]func(*cli.Dependencies){
		"factory absent": func(dependencies *cli.Dependencies) {
			dependencies.NewLauncher = nil
		},
		"factory returns nil": func(dependencies *cli.Dependencies) {
			dependencies.NewLauncher = func(string) (cli.Launcher, error) { return nil, nil }
		},
	}
	for name, arrange := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dependencies := dependenciesFor(&clitest.RecordingLauncher{})
			arrange(&dependencies)
			stderr := new(bytes.Buffer)
			if exit := cli.Run(context.Background(), testConfig(), []string{"cmd"}, new(bytes.Buffer), stderr,
				dependencies); exit != 1 {
				t.Fatalf("Run() = %d, want 1", exit)
			}
			if !strings.Contains(stderr.String(), "launcher dependency is not configured") {
				t.Fatalf("stderr = %q, want missing launcher diagnostic", stderr.String())
			}
		})
	}
}

func TestRunPropagatesCommandExitCode(t *testing.T) {
	t.Parallel()
	launcher := &clitest.RecordingLauncher{Err: clitest.ExitError{Code: 23, Message: "command failed"}}
	if exit := cli.Run(context.Background(), testConfig(), []string{"cmd"}, new(bytes.Buffer), new(bytes.Buffer),
		dependenciesFor(launcher)); exit != 23 {
		t.Fatalf("Run() = %d, want 23", exit)
	}
}

func testConfig() cli.Config {
	return cli.Config{
		Name:         "test-safe",
		Product:      projectenv.ProductCodex,
		DefaultImage: "default:image",
		Usage:        "usage",
		ValidateInvocation: func(args []string) error {
			if len(args) == 0 {
				return errors.New("command is required")
			}
			return nil
		},
		BuildCommand: func(configured, invocation []string) []string {
			return append(append([]string(nil), configured...), invocation...)
		},
	}
}

func testResolvedConfig() cli.ResolvedConfig {
	return cli.ResolvedConfig{
		Plan:          launchplan.Plan{ProjectRoot: "/project", WorkingDir: "/project"},
		Image:         "resolved:image",
		Options:       launchplan.Options{NoHostPorts: true},
		ProjectConfig: projectenv.ProjectConfig{Codex: projectenv.ProductConfig{Arguments: []string{"configured"}}},
		DefaultRoles: []projectenv.MountRole{
			projectenv.RoleCodexHome, projectenv.RoleClaudeHome, projectenv.RoleClineState,
		},
		HostHome: "/home/test",
	}
}

func dependenciesFor(launcher cli.Launcher) cli.Dependencies {
	return cli.Dependencies{
		Discover: func(context.Context, string) (gitproject.Project, error) {
			return gitproject.Project{}, nil
		},
		ResolveConfig: func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
			return testResolvedConfig(), nil
		},
		NewLauncher: func(string) (cli.Launcher, error) { return launcher, nil },
	}
}

func TestRunRejectsRemovedNoHostMCPFlag(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	exit := cli.Run(context.Background(), testConfig(), []string{"--no-host-mcp", "cmd"}, new(bytes.Buffer), stderr,
		clitest.PanicDependencies())
	if exit != 2 || !strings.Contains(stderr.String(), "unknown flag") {
		t.Fatalf("exit = %d, stderr = %q, want exit 2 with unknown flag", exit, stderr.String())
	}
}

func productConfig() cli.Config {
	config := testConfig()
	config.UpdateUsage = "update usage"
	return config
}

func TestRunProductUpdateBypassesProjectDiscovery(t *testing.T) {
	t.Parallel()
	var updated string
	exit := cli.RunProduct(context.Background(), productConfig(), []string{"update"}, io.Discard, io.Discard,
		cli.ProductDependencies{
			Launch: clitest.PanicDependencies(),
			Update: func(_ context.Context, image string, _, _ io.Writer) error {
				updated = image
				return nil
			},
		})
	if exit != 0 || updated != "default:image" {
		t.Fatalf("RunProduct(update) = %d, updated image %q; want 0 and the default image", exit, updated)
	}
}

func TestRunProductUpdateRejectsArguments(t *testing.T) {
	t.Parallel()
	called := false
	stderr := new(bytes.Buffer)
	exit := cli.RunProduct(context.Background(), productConfig(), []string{"update", "latest"}, io.Discard, stderr,
		cli.ProductDependencies{Update: func(context.Context, string, io.Writer, io.Writer) error {
			called = true
			return nil
		}})
	if exit != 2 || called || !strings.Contains(stderr.String(), "arguments are not supported") ||
		!strings.Contains(stderr.String(), "update usage") {
		t.Fatalf("RunProduct(update latest) = %d, called = %t, stderr = %q", exit, called, stderr.String())
	}
}

func TestRunProductUpdatePreservesContainerExitCode(t *testing.T) {
	t.Parallel()
	exit := cli.RunProduct(context.Background(), productConfig(), []string{"update"}, io.Discard, io.Discard,
		cli.ProductDependencies{Update: func(context.Context, string, io.Writer, io.Writer) error {
			return clitest.ExitError{Code: 23}
		}})
	if exit != 23 {
		t.Fatalf("RunProduct(update) = %d, want 23", exit)
	}
}

func TestRunProductForwardsUpdateAfterSeparatorToTheLaunch(t *testing.T) {
	t.Parallel()
	recording := &clitest.RecordingLauncher{}
	exit := cli.RunProduct(context.Background(), productConfig(), []string{"--", "update"}, io.Discard, io.Discard,
		cli.ProductDependencies{
			Launch: dependenciesFor(recording),
			Update: func(context.Context, string, io.Writer, io.Writer) error {
				t.Fatal("update after -- must not call the host updater")
				return nil
			},
		})
	if exit != 0 || len(recording.Command) == 0 || recording.Command[len(recording.Command)-1] != "update" {
		t.Fatalf("RunProduct(-- update) = %d, command = %#v", exit, recording.Command)
	}
}

func TestRunProductUpdateHelpPrintsUpdateUsage(t *testing.T) {
	t.Parallel()
	stdout := new(bytes.Buffer)
	exit := cli.RunProduct(context.Background(), productConfig(), []string{"update", "--help"}, stdout, io.Discard,
		cli.ProductDependencies{Update: func(context.Context, string, io.Writer, io.Writer) error {
			t.Fatal("update --help must not run the updater")
			return nil
		}})
	if exit != 0 || stdout.String() != "update usage\n" {
		t.Fatalf("RunProduct(update --help) = %d, stdout = %q; want 0 and the update usage", exit, stdout.String())
	}
}

func TestRunPrintsAbsentRoleCause(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	config := testConfig()
	config.StateRole = projectenv.RoleOMPState
	deps := dependenciesFor(&clitest.RecordingLauncher{})
	deps.ResolveConfig = func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
		resolved := testResolvedConfig()
		resolved.DefaultRoles = nil
		resolved.AbsentRoleCauses = map[projectenv.MountRole]string{projectenv.RoleOMPState: "because of XDG"}
		return resolved, nil
	}
	if exit := cli.Run(context.Background(), config, []string{"cmd"}, new(bytes.Buffer), stderr, deps); exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	want := "test-safe: warning: " + launchplan.DegradationMessage(projectenv.RoleOMPState) + "; because of XDG\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

func TestRunPrintsProductWarnings(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	config := testConfig()
	config.Warnings = func(resolved cli.ResolvedConfig) []string {
		return []string{"first for " + resolved.HostHome, "second"}
	}
	deps := dependenciesFor(&clitest.RecordingLauncher{})
	deps.ResolveConfig = func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
		resolved := testResolvedConfig()
		resolved.Warnings = []string{"generic"}
		return resolved, nil
	}
	if exit := cli.Run(context.Background(), config, []string{"cmd"}, new(bytes.Buffer), stderr, deps); exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	want := "test-safe: warning: generic\ntest-safe: warning: first for /home/test\ntest-safe: warning: second\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

// launchFunc is a Launcher that runs a function, so a test can mark where the launch falls in the output.
type launchFunc func() error

func (launch launchFunc) Launch(context.Context, launchplan.Plan, string, []string, launchplan.Options) error {
	return launch()
}

// unreadStdin fails the test when the launch reads standard input.
type unreadStdin struct{ t *testing.T }

func (stdin unreadStdin) Read([]byte) (int, error) {
	stdin.t.Error("standard input was read")
	return 0, io.EOF
}

const (
	gapHeader = "test-safe: host configuration is not fully connected:\n"
	gapFix    = "Fix: run \"agents-safe init --update\" on the host, then start a new session.\n"
	gapPrompt = "Press Enter to start anyway, Ctrl-C to cancel.\n"
)

// gapItems are the block items of gapDependencies: the omitted roles in canonical order, then the product gap.
var gapItems = "  - " + launchplan.DegradationMessage(projectenv.RoleCodexHome) + "\n" +
	"  - " + launchplan.DegradationMessage(projectenv.RoleHostMCPChannel) + "\n" +
	"  - product gap\n"

func colouredGapHeader() string {
	return "\x1b[1;33m" + strings.TrimSuffix(gapHeader, "\n") + "\x1b[0m\n"
}

// gapConfig is a product launcher whose own state role the host never had, with one product warning and one product
// gap.
func gapConfig() cli.Config {
	config := testConfig()
	config.StateRole = projectenv.RoleOMPState
	config.Warnings = func(cli.ResolvedConfig) []string { return []string{"product"} }
	config.Gaps = func(cli.ResolvedConfig) []string { return []string{"product gap"} }
	return config
}

// gapDependencies resolves two omitted roles the host offers and one generic warning; the launch writes LAUNCH to
// stderr and returns err.
func gapDependencies(stderr io.Writer, stdin io.Reader, interactive bool, err error) cli.Dependencies {
	deps := dependenciesFor(launchFunc(func() error {
		fmt.Fprintln(stderr, "LAUNCH")
		return err
	}))
	deps.ResolveConfig = func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
		resolved := testResolvedConfig()
		resolved.DefaultRoles = nil
		resolved.Degradations = []launchplan.Degradation{{Role: "codex_home"}, {Role: "host_mcp_channel"}}
		resolved.Warnings = []string{"generic"}
		return resolved, nil
	}
	deps.Stdin = stdin
	deps.Interactive = func() bool { return interactive }
	return deps
}

// gapWarnings are the warning lines of gapConfig and gapDependencies: the absent product state role, then the generic
// and the product warning.
var gapWarnings = "test-safe: warning: " + launchplan.DegradationMessage(projectenv.RoleOMPState) + "\n" +
	"test-safe: warning: generic\ntest-safe: warning: product\n"

// TestRunPrintsGapBlockWithoutWaitingWhenNotInteractive: the gaps form one block after every warning line and before
// the launch, without colour or prompt; stdin is not read; the block repeats after the launch returns.
func TestRunPrintsGapBlockWithoutWaitingWhenNotInteractive(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	exit := cli.Run(context.Background(), gapConfig(), []string{"cmd"}, new(bytes.Buffer), stderr,
		gapDependencies(stderr, unreadStdin{t}, false, nil))
	if exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	block := gapHeader + gapItems + gapFix
	if want := gapWarnings + block + "LAUNCH\n" + block; stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
	if strings.Contains(stderr.String(), "to add mount roles") {
		t.Fatalf("stderr = %q, want no separate update hint", stderr.String())
	}
}

// TestRunTreatsNonFileStderrAsNotInteractive: with no Interactive seam, a stderr that is not a terminal file never
// waits for input.
func TestRunTreatsNonFileStderrAsNotInteractive(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	deps := gapDependencies(stderr, unreadStdin{t}, false, nil)
	deps.Interactive = nil
	if exit := cli.Run(context.Background(), gapConfig(), []string{"cmd"}, new(bytes.Buffer), stderr, deps); exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	if strings.Contains(stderr.String(), gapPrompt) || strings.Contains(stderr.String(), "\x1b[") {
		t.Fatalf("stderr = %q, want no prompt and no colour", stderr.String())
	}
}

// TestRunWaitsForEnterWhenInteractive: on a terminal the header is bold yellow, the prompt follows the block, and the
// launch waits for a newline. The wait reads one byte at a time so input after the newline stays for the agent. The
// repeat after the launch has no prompt.
func TestRunWaitsForEnterWhenInteractive(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	stdin := strings.NewReader("typed\nfor the agent")
	exit := cli.Run(context.Background(), gapConfig(), []string{"cmd"}, new(bytes.Buffer), stderr,
		gapDependencies(stderr, stdin, true, nil))
	if exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	block := colouredGapHeader() + gapItems + gapFix
	if want := gapWarnings + block + gapPrompt + "LAUNCH\n" + block; stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
	if stdin.Len() != len("for the agent") {
		t.Fatalf("unread input = %d bytes, want the bytes after the newline left unread", stdin.Len())
	}
}

// TestRunCancelsAtEndOfInput: end of input before a newline cancels the launch before any Docker work.
func TestRunCancelsAtEndOfInput(t *testing.T) {
	t.Parallel()
	for name, input := range map[string]string{"empty": "", "no newline": "partial"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			stderr := new(bytes.Buffer)
			deps := gapDependencies(stderr, strings.NewReader(input), true, nil)
			deps.NewLauncher = func(string) (cli.Launcher, error) {
				t.Error("NewLauncher called after a cancelled wait")
				return nil, errors.New("launcher constructed")
			}
			exit := cli.Run(context.Background(), gapConfig(), []string{"cmd"}, new(bytes.Buffer), stderr, deps)
			if exit != 1 {
				t.Fatalf("Run() = %d, want 1", exit)
			}
			want := gapWarnings + colouredGapHeader() + gapItems + gapFix + gapPrompt + "test-safe: launch cancelled\n"
			if stderr.String() != want {
				t.Fatalf("stderr = %q, want %q", stderr.String(), want)
			}
		})
	}
}

// TestRunRepeatsGapBlockAfterFailedLaunch: a failed launch prints its error, then the block, and keeps its status.
func TestRunRepeatsGapBlockAfterFailedLaunch(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	exit := cli.Run(context.Background(), gapConfig(), []string{"cmd"}, new(bytes.Buffer), stderr,
		gapDependencies(stderr, unreadStdin{t}, false, clitest.ExitError{Code: 23, Message: "boom"}))
	if exit != 23 {
		t.Fatalf("Run() = %d, want 23", exit)
	}
	block := gapHeader + gapItems + gapFix
	if want := gapWarnings + block + "LAUNCH\ntest-safe: boom\n" + block; stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

// TestRunPrintsNoGapBlockWithoutGaps: the product's own state role that the host never had keeps its warning line
// and is not a gap; with no gap there is no block, no wait, and no repeat.
func TestRunPrintsNoGapBlockWithoutGaps(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	config := gapConfig()
	config.Gaps = func(cli.ResolvedConfig) []string { return nil }
	deps := gapDependencies(stderr, unreadStdin{t}, true, nil)
	deps.ResolveConfig = func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
		resolved := testResolvedConfig()
		resolved.DefaultRoles = nil
		return resolved, nil
	}
	if exit := cli.Run(context.Background(), config, []string{"cmd"}, new(bytes.Buffer), stderr, deps); exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	want := "test-safe: warning: " + launchplan.DegradationMessage(projectenv.RoleOMPState) +
		"\ntest-safe: warning: product\nLAUNCH\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

// TestRunFixNamesTheLaunchedProject: a launch given --project names the worktree root in the Fix line, so the
// command updates the worktree that was launched, not the current directory's. The root is one shell word, so the
// command can be pasted; a root with a double quote drops the outer quotes, which could not hold it.
func TestRunFixNamesTheLaunchedProject(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct{ root, command string }{
		"plain":           {"/other/repo", `"agents-safe init --update --project /other/repo"`},
		"safe characters": {"/w/a+b-c:d@e%f,g=h_i.j", `"agents-safe init --update --project /w/a+b-c:d@e%f,g=h_i.j"`},
		"space":           {"/work/my repo", `"agents-safe init --update --project '/work/my repo'"`},
		"apostrophe":      {"/work/it's", `"agents-safe init --update --project '/work/it'\''s'"`},
		"metacharacters":  {"/work/$x;y\\z", `"agents-safe init --update --project '/work/$x;y\z'"`},
		"double quote":    {`/work/a"b`, `agents-safe init --update --project '/work/a"b'`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			stderr := new(bytes.Buffer)
			deps := gapDependencies(stderr, unreadStdin{t}, false, nil)
			deps.Discover = func(_ context.Context, path string) (gitproject.Project, error) {
				return gitproject.Project{RequestedDir: path, WorktreeRoot: test.root}, nil
			}
			args := []string{"--project", test.root + "/sub", "cmd"}
			if exit := cli.Run(context.Background(), testConfig(), args, new(bytes.Buffer), stderr, deps); exit != 0 {
				t.Fatalf("Run() = %d", exit)
			}
			want := "LAUNCH\n" + gapHeader + "  - " + launchplan.DegradationMessage(projectenv.RoleCodexHome) + "\n" +
				"  - " + launchplan.DegradationMessage(projectenv.RoleHostMCPChannel) + "\n" +
				"Fix: run " + test.command + " on the host, then start a new session.\n"
			if !strings.HasSuffix(stderr.String(), want) {
				t.Fatalf("stderr = %q, want suffix %q", stderr.String(), want)
			}
		})
	}
}
