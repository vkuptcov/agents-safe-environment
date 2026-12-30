// Command codex-safe runs interactive Codex in the isolated project environment.
package main

import (
	"context"
	"os"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/launchcli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

const usage = `Usage: codex-safe update
       codex-safe [--project PATH] [--image REF] [--no-host-ports] [--use-host-python-venv] [--keep-container] [--docker-storage MODE] [--force-exec] [-- CODEX ARG...]

Run interactive Codex for the current Git project inside an ephemeral Sysbox container.
Arguments after -- are forwarded to Codex; the launcher never runs another executable.

The update command updates the Linux Codex installation shared by managed containers.

` + cli.LaunchFlagsUsage

const updateUsage = `Usage: codex-safe update

Update the Linux Codex installation in the Docker named volume shared by managed containers.
This command needs Docker and the default image, but does not need Git or Sysbox.`

// config returns the codex-safe launcher configuration. It is a function so tests can drive the
// same command policy the binary uses.
func config() cli.Config {
	return cli.Config{
		Name:         "codex-safe",
		Product:      projectenv.ProductCodex,
		DefaultImage: launcher.DefaultImage,
		Usage:        usage,
		UpdateUsage:  updateUsage,
		// The product always runs the volume-backed Codex executable. Arguments after -- are Codex
		// arguments, never a standalone executable, so no arbitrary command reaches the container.
		BuildCommand: launcher.CodexCommand,
		StateRole:    projectenv.RoleCodexHome,
	}
}

func main() {
	dependencies := cli.ProductDependencies{Launch: launchcli.Dependencies(), Update: launcher.UpdateCodex}
	os.Exit(cli.RunProduct(context.Background(), config(), os.Args[1:], os.Stdout, os.Stderr, dependencies))
}
