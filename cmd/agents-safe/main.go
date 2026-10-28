// Command agents-safe runs a requested command in the isolated project environment.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/spf13/pflag"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launchcli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

const defaultImage = "agents-safe-mvp:local"

const usage = `Usage: agents-safe init [--project PATH]
       agents-safe [--project PATH] [--image REF] [--no-host-mcp] [--ollama-enabled[=BOOL]] [--use-host-python-venv] [--keep-container] [--docker-storage MODE] [--force-exec] [--] COMMAND [ARG...]

Run a command for the current Git project inside an ephemeral Sysbox container.
Options must appear before COMMAND; COMMAND is executed directly without a shell.

The init command creates local .agents-safe templates without modifying the root .gitignore.
Use agents-safe -- init to execute a container command named init.

  --no-host-mcp  Do not forward host MCP servers into the container. By default eligible loopback
                 servers from Codex, Claude, and Cline host configuration use one confined relay.
  --ollama-enabled[=BOOL] Request (or with =false, refuse) the host Ollama forward for this launch,
                 overriding [ollama] mode and the [agents] ollama_enabled key.
  --use-host-python-venv Expose project-local host Python virtual environments instead of masking them.
  --docker-storage MODE  Nested Docker storage: branch (default), project, or shared.
  --keep-container Keep the session container after it stops; the next launch restarts it instead of creating a new one.
  --force-exec   Execute in the owned running container despite a creation fingerprint mismatch.
  --image        Explicitly select an image and bypass automatic .agents-safe/Dockerfile selection.`

const initUsage = `Usage: agents-safe init [--project PATH] [--host-caches=auto|none|go_build,go_modules,uv]

Create missing .agents-safe/Dockerfile.sample, .agents-safe/common.toml, .agents-safe/config.toml, and
.agents-safe/.gitignore files at the selected Git worktree root. common.toml holds portable settings shared by every
worktree and is trackable; config.toml holds host-specific mounts and caches and may override any common.toml value.
--host-caches defaults to auto and snapshots existing host Go and uv caches only for a newly created config.toml.
Initialization does not construct a Docker launcher or modify the root .gitignore.`

type initializationResult struct {
	projectenv.Initialization
	Caches      []projectenv.DependencyCacheConfig
	Diagnostics []string
	Warnings    []string
}

type commandDependencies struct {
	discover      func(context.Context, string) (gitproject.Project, error)
	resolveConfig func(gitproject.Project, string, launchplan.Overrides) (cli.ResolvedConfig, error)
	initialize    func(context.Context, gitproject.Project, launchcli.HostCacheSelection) (initializationResult, error)
	newLauncher   func(string) (cli.Launcher, error)
}

// config returns the agents-safe launcher configuration. It is a function so tests can drive the
// same command policy the binary uses.
func config() cli.Config {
	return cli.Config{
		Name:         "agents-safe",
		Product:      projectenv.ProductAgents,
		DefaultImage: defaultImage,
		Usage:        usage,
		// agents-safe requires a command; every argument stays a separate argv element and runs
		// directly through the session wrapper without a shell.
		ValidateInvocation: func(args []string) error {
			if len(args) == 0 {
				return errors.New("command is required")
			}
			return nil
		},
		BuildCommand: func(_ []string, args []string) []string { return args },
	}
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, productionDependencies()))
}

func productionDependencies() commandDependencies {
	return commandDependencies{
		discover:      gitproject.Discover,
		resolveConfig: launchcli.ResolveConfig,
		initialize: func(ctx context.Context, project gitproject.Project, selection launchcli.HostCacheSelection) (initializationResult, error) {
			result := initializationResult{}
			// Each provider runs only for its missing file and shares one host snapshot; cache discovery runs
			// solely for a missing config.toml.
			resolveHost := sync.OnceValues(launcher.ResolveHostEnvironment)
			portable := func() (projectenv.ProjectConfig, error) {
				host, err := resolveHost()
				if err != nil {
					return projectenv.ProjectConfig{}, err
				}
				return launcher.DefaultProjectConfig(project, host, defaultImage)
			}
			local := func() (projectenv.ProjectConfig, error) {
				host, err := resolveHost()
				if err != nil {
					return projectenv.ProjectConfig{}, err
				}
				config, resolution, err := launchcli.GenerateDefaultConfig(ctx, project, host, defaultImage, selection)
				if err != nil {
					return projectenv.ProjectConfig{}, err
				}
				result.Caches = resolution.Caches
				result.Diagnostics = resolution.Diagnostics
				result.Warnings = resolution.Warnings
				return config, nil
			}
			initialization, err := projectenv.InitializeLazy(project.WorktreeRoot, portable, local)
			if err != nil {
				return initializationResult{}, err
			}
			result.Initialization = initialization
			return result, nil
		},
		newLauncher: func(hostHome string) (cli.Launcher, error) {
			return launcher.NewDockerLauncher(hostHome)
		},
	}
}

func run(
	ctx context.Context,
	args []string,
	stdout io.Writer,
	stderr io.Writer,
	dependencies commandDependencies,
) int {
	if len(args) > 0 && args[0] == "init" {
		return runInit(ctx, args[1:], stdout, stderr, dependencies)
	}

	return cli.Run(
		ctx,
		config(),
		args,
		stdout,
		stderr,
		cli.Dependencies{
			Discover:      dependencies.discover,
			ResolveConfig: dependencies.resolveConfig,
			NewLauncher:   dependencies.newLauncher,
		},
	)
}

func runInit(
	ctx context.Context,
	args []string,
	stdout io.Writer,
	stderr io.Writer,
	dependencies commandDependencies,
) int {
	flags := pflag.NewFlagSet("agents-safe init", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.SetInterspersed(false)
	projectPath := flags.String("project", ".", "Git project path")
	hostCaches := flags.String("host-caches", "auto", "Host caches: auto, none, or go_build,go_modules,uv")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			fmt.Fprintln(stdout, initUsage)
			return 0
		}
		fmt.Fprintf(stderr, "agents-safe init: %v\n", err)
		fmt.Fprintln(stderr, initUsage)
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "agents-safe init: positional arguments are not supported")
		fmt.Fprintln(stderr, initUsage)
		return 2
	}
	selection, err := launchcli.ParseHostCacheSelection(*hostCaches)
	if err != nil {
		fmt.Fprintf(stderr, "agents-safe init: %v\n", err)
		return 2
	}

	project, err := dependencies.discover(ctx, *projectPath)
	if err != nil {
		fmt.Fprintf(stderr, "agents-safe init: %v\n", err)
		return 1
	}
	result, err := dependencies.initialize(ctx, project, selection)
	if err != nil {
		fmt.Fprintf(stderr, "agents-safe init: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Initialized %s\n", result.Path)
	if result.CreatedCommon {
		fmt.Fprintln(stdout, "Created common.toml with portable defaults; commit it to share them across worktrees.")
	} else {
		fmt.Fprintln(stdout, "Existing common.toml preserved.")
	}
	if !result.CreatedConfig {
		fmt.Fprintln(stdout, "Existing config.toml preserved; host cache snapshot unchanged.")
		return 0
	}
	if len(result.Caches) == 0 && selection.Auto {
		fmt.Fprintln(stdout, "No existing shared read-write host dependency caches detected")
	}
	for _, diagnostic := range result.Diagnostics {
		fmt.Fprintf(stderr, "agents-safe init: %s\n", diagnostic)
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(stderr, "agents-safe init: warning: %s\n", warning)
	}
	for _, cache := range result.Caches {
		fmt.Fprintf(stdout, "Host dependency cache: %s  %s  shared_rw\n", cache.Kind, cache.Source)
	}
	return 0
}
