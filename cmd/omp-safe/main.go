// Command omp-safe runs the OMP CLI in the isolated project environment.
package main

import (
	"context"
	"os"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/launchcli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

const usage = `Usage: omp-safe update
       omp-safe [--project PATH] [--image REF] [--no-host-ports] [--use-host-python-venv] [--keep-container] [--docker-storage MODE] [--force-exec] [-- OMP ARG...]

Run the OMP CLI for the current Git project inside the shared ephemeral Sysbox container.
Arguments after -- are forwarded to OMP; the launcher never runs another executable.

The update command updates the Linux OMP installation shared by managed containers.

` + cli.LaunchFlagsUsage

const updateUsage = `Usage: omp-safe update

Update the Linux OMP installation in the Docker named volume shared by managed containers.
This command needs Docker and the default image, but does not need Git or Sysbox.`

func config() cli.Config {
	return cli.Config{
		Name:         "omp-safe",
		Product:      projectenv.ProductOMP,
		DefaultImage: launcher.DefaultImage,
		Usage:        usage,
		UpdateUsage:  updateUsage,
		BuildCommand: launcher.OMPCommand,
		StateRole:    projectenv.RoleOMPState,
		Warnings:     launchcli.OMPWarnings,
	}
}

// dependencies are omp-safe's production operations: the shared launch, which also reports the OMP port gap, and
// the OMP update.
func dependencies() cli.ProductDependencies {
	return cli.ProductDependencies{
		Launch: launchcli.DependenciesWithGaps(launchcli.OMPGaps),
		Update: launcher.UpdateOMP,
	}
}

func main() {
	os.Exit(cli.RunProduct(context.Background(), config(), os.Args[1:], os.Stdout, os.Stderr, dependencies()))
}
