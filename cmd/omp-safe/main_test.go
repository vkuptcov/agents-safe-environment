package main

import (
	"bytes"
	"context"
	"io"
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
	if exit != 0 || updated != defaultImage {
		t.Fatalf("RunProduct(update) = %d, updated image %q; want 0 and %q", exit, updated, defaultImage)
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
	if cfg.Warnings == nil || cfg.Gaps == nil {
		t.Fatal("config does not wire the OMP warnings and gaps")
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
