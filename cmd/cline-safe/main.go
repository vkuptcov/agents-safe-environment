// Command cline-safe runs the Cline CLI in the isolated project environment.
package main

import (
	"context"
	"os"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/launchcli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

const usage = `Usage: cline-safe update
       cline-safe [--project PATH] [--image REF] [--no-host-ports] [--use-host-python-venv] [--keep-container] [--docker-storage MODE] [--force-exec] [-- CLINE ARG...]

Run the Cline CLI for the current Git project inside the shared ephemeral Sysbox container.
Arguments after -- are forwarded to Cline; the launcher never runs another executable.

The update command updates the Linux Cline installation shared by managed containers.

` + cli.LaunchFlagsUsage

const updateUsage = `Usage: cline-safe update

Update the Linux Cline installation in the Docker named volume shared by managed containers.
This command needs Docker and the default image, but does not need Git or Sysbox.`

func config() cli.Config {
	return cli.Config{
		Name:         "cline-safe",
		Product:      projectenv.ProductCline,
		DefaultImage: launcher.DefaultImage,
		Usage:        usage,
		UpdateUsage:  updateUsage,
		BuildCommand: launcher.ClineCommand,
		StateRole:    projectenv.RoleClineState,
	}
}

func main() {
	dependencies := cli.ProductDependencies{Launch: launchcli.Dependencies(), Update: launcher.UpdateCline}
	os.Exit(cli.RunProduct(context.Background(), config(), os.Args[1:], os.Stdout, os.Stderr, dependencies))
}
