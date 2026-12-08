package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
	"github.com/vkuptcov/agents-safe-environment/internal/testutil/clitest"
)

func TestConfigBuildsConfiguredOMPCommand(t *testing.T) {
	t.Parallel()
	recording := &clitest.RecordingLauncher{}
	if exit := cli.Run(context.Background(), config(), []string{"--force-exec", "--", "-p", "hi"},
		new(bytes.Buffer), new(bytes.Buffer), ompDependencies(recording)); exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	want := []string{launcher.OMPBinaryPath, "--model", "a", "-p", "hi"}
	if !reflect.DeepEqual(recording.Command, want) {
		t.Fatalf("command = %#v, want %#v", recording.Command, want)
	}
	if !recording.Options.ForceExec {
		t.Fatalf("options = %#v, want ForceExec", recording.Options)
	}
}

func TestConfigWarnsWhenHostOMPStateIsAbsent(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	if exit := cli.Run(context.Background(), config(), nil, new(bytes.Buffer), stderr,
		ompDependencies(&clitest.RecordingLauncher{})); exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	if !strings.Contains(stderr.String(), "omp-safe: warning:") || !strings.Contains(stderr.String(), "ephemeral") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestUpdateRunsBeforeProjectDiscovery(t *testing.T) {
	t.Parallel()
	var updated string
	exit := cli.RunProduct(context.Background(), config(), []string{"update"}, io.Discard, io.Discard,
		cli.ProductDependencies{
			Launch: clitest.PanicDependencies(),
			Update: func(_ context.Context, image string, _, _ io.Writer) error {
				updated = image
				return nil
			},
		})
	if exit != 0 || updated != launcher.DefaultImage {
		t.Fatalf("RunProduct(update) = %d, updated image %q; want 0 and %q", exit, updated, launcher.DefaultImage)
	}
}

func TestUpdateAfterSeparatorLaunchesOMP(t *testing.T) {
	t.Parallel()
	recording := &clitest.RecordingLauncher{}
	exit := cli.RunProduct(context.Background(), config(), []string{"--", "update"}, io.Discard, io.Discard,
		cli.ProductDependencies{
			Launch: ompDependencies(recording),
			Update: func(context.Context, string, io.Writer, io.Writer) error {
				t.Fatal("update after -- must not call the host updater")
				return nil
			},
		})
	want := []string{launcher.OMPBinaryPath, "--model", "a", "update"}
	if exit != 0 || !reflect.DeepEqual(recording.Command, want) {
		t.Fatalf("RunProduct(-- update) = %d, command = %#v, want %#v", exit, recording.Command, want)
	}
}

func TestUsageNamesOMP(t *testing.T) {
	t.Parallel()
	cfg := config()
	for name, text := range map[string]string{"usage": cfg.Usage, "update usage": cfg.UpdateUsage} {
		if !strings.Contains(text, "omp-safe") || !strings.Contains(text, "OMP") {
			t.Fatalf("%s = %q, want it to name omp-safe and OMP", name, text)
		}
	}
	if cfg.Product != projectenv.ProductOMP || cfg.StateRole != projectenv.RoleOMPState {
		t.Fatalf("config product/role = %q/%q", cfg.Product, cfg.StateRole)
	}
	if cfg.Warnings == nil {
		t.Fatal("config does not wire the OMP warnings")
	}
}

// TestDependenciesReportOMPPortGaps: omp-safe's launch reports the ports OMP configuration names and the worktree
// does not forward. The other product binaries launch without that hook, so this fails if main uses theirs.
func TestDependenciesReportOMPPortGaps(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	root := filepath.Join(base, "project")
	gitDir := filepath.Join(root, ".git")
	contextPath := filepath.Join(root, projectenv.Directory)
	for _, path := range []string{filepath.Join(home, ".omp", "agent"), gitDir, contextPath} {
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
	for name, value := range map[string]string{
		"HOME": home, "CODEX_HOME": "", "CLAUDE_CONFIG_DIR": "", "XDG_DATA_HOME": "", "XDG_STATE_HOME": "",
		"GIT_CONFIG_GLOBAL": filepath.Join(home, ".gitconfig"), "XDG_RUNTIME_DIR": runtimeDir,
		"OMP_AUTH_ENCRYPT": "false",
	} {
		t.Setenv(name, value)
	}
	for path, content := range map[string]string{
		filepath.Join(contextPath, projectenv.ConfigName): "[common]\nimage = \"local:image\"\n",
		filepath.Join(root, ".env"):                       "OPENAI_BASE_URL=http://localhost:8000/v1\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	project := gitproject.Project{
		Branch: "main", RequestedDir: root, WorktreeRoot: root, PrimaryRoot: root, CommonGitDir: gitDir,
	}

	resolved, err := dependencies().Launch.ResolveConfig(project, launcher.DefaultImage, launchplan.Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"OMP configuration names host ports this worktree does not forward: openai = 8000 (.env)"}
	if !reflect.DeepEqual(resolved.Gaps, want) {
		t.Fatalf("ResolveConfig() gaps = %#v, want %#v", resolved.Gaps, want)
	}
}

func ompDependencies(productLauncher cli.Launcher) cli.Dependencies {
	return cli.Dependencies{
		Discover: func(context.Context, string) (gitproject.Project, error) { return gitproject.Project{}, nil },
		ResolveConfig: func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
			return cli.ResolvedConfig{
				Plan:  launchplan.Plan{},
				Image: "image",
				ProjectConfig: projectenv.ProjectConfig{
					OMP: projectenv.ProductConfig{Arguments: []string{"--model", "a"}},
				},
			}, nil
		},
		NewLauncher: func(string) (cli.Launcher, error) { return productLauncher, nil },
	}
}
