package main

import (
	"bytes"
	"context"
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

func TestConfigBuildsConfiguredClaudeCommand(t *testing.T) {
	t.Parallel()
	recording := &clitest.RecordingLauncher{}
	if exit := cli.Run(context.Background(), config(), []string{"--force-exec", "--", "--permission-mode", "plan"},
		new(bytes.Buffer), new(bytes.Buffer), claudeDependencies(recording)); exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	want := []string{launcher.ClaudeBinaryPath, "--model", "opus", "--permission-mode", "plan"}
	if !reflect.DeepEqual(recording.Command, want) {
		t.Fatalf("command = %#v, want %#v", recording.Command, want)
	}
	if !recording.Options.ForceExec {
		t.Fatalf("options = %#v, want ForceExec", recording.Options)
	}
}

func TestConfigWarnsWhenHostClaudeStateIsAbsent(t *testing.T) {
	t.Parallel()
	stderr := new(bytes.Buffer)
	if exit := cli.Run(context.Background(), config(), nil, new(bytes.Buffer), stderr,
		claudeDependencies(&clitest.RecordingLauncher{})); exit != 0 {
		t.Fatalf("Run() = %d", exit)
	}
	if !strings.Contains(stderr.String(), "host Claude Code state") || !strings.Contains(stderr.String(), "ephemeral") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func claudeDependencies(productLauncher cli.Launcher) cli.Dependencies {
	return cli.Dependencies{
		Discover: func(context.Context, string) (gitproject.Project, error) { return gitproject.Project{}, nil },
		ResolveConfig: func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error) {
			return cli.ResolvedConfig{
				Plan:  launchplan.Plan{},
				Image: "image",
				ProjectConfig: projectenv.ProjectConfig{Claude: projectenv.ProductConfig{
					Arguments: []string{"--permission-mode", "auto", "--model", "opus"},
				}},
			}, nil
		},
		NewLauncher: func(string) (cli.Launcher, error) { return productLauncher, nil },
	}
}
