// Command claude-safe runs interactive Claude Code in the isolated project environment.
package main

import (
	"context"
	"os"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/launchcli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

const usage = `Usage: claude-safe update
       claude-safe [--project PATH] [--image REF] [--no-host-ports] [--use-host-python-venv] [--keep-container] [--docker-storage MODE] [--force-exec] [-- CLAUDE ARG...]

Run interactive Claude Code for the current Git project inside the shared ephemeral Sysbox container.
Arguments after -- are forwarded to Claude Code; the launcher never runs another executable.

The update command updates the Linux Claude Code installation shared by managed containers.

` + cli.LaunchFlagsUsage

const updateUsage = `Usage: claude-safe update

Update the Linux Claude Code installation in the Docker named volume shared by managed containers.
This command needs Docker and the default image, but does not need Git or Sysbox.`

func config() cli.Config {
	return cli.Config{
		Name:         "claude-safe",
		Product:      projectenv.ProductClaude,
		DefaultImage: launcher.DefaultImage,
		Usage:        usage,
		UpdateUsage:  updateUsage,
		BuildCommand: launcher.ClaudeCommand,
		StateRole:    projectenv.RoleClaudeHome,
	}
}

func main() {
	dependencies := cli.ProductDependencies{Launch: launchcli.Dependencies(), Update: launcher.UpdateClaude}
	os.Exit(cli.RunProduct(context.Background(), config(), os.Args[1:], os.Stdout, os.Stderr, dependencies))
}
