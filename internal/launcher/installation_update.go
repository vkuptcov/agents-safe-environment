package launcher

import (
	"context"
	"fmt"
	"io"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
)

// installation names one product's shared executable volume and the image entrypoint that writes it.
type installation struct {
	product    string
	volume     string
	root       string
	entrypoint string
}

var (
	codexInstallation = installation{
		product: "Codex", volume: CodexInstallationVolume, root: CodexInstallationRoot,
		entrypoint: "/usr/local/bin/codex-safe-update",
	}
	claudeInstallation = installation{
		product: "Claude Code", volume: ClaudeInstallationVolume, root: ClaudeInstallationRoot,
		entrypoint: "/usr/local/bin/claude-safe-update",
	}
	clineInstallation = installation{
		product: "Cline", volume: ClineInstallationVolume, root: ClineInstallationRoot,
		entrypoint: "/usr/local/bin/cline-safe-update",
	}
	ompInstallation = installation{
		product: "OMP", volume: OMPInstallationVolume, root: OMPInstallationRoot,
		entrypoint: "/usr/local/bin/omp-safe-update",
	}
)

// UpdateCodex runs the image's official-installer wrapper with the shared Codex installation volume writable.
func UpdateCodex(ctx context.Context, image string, stdout, stderr io.Writer) error {
	return codexInstallation.update(ctx, newUpdateClient(), image, stdout, stderr)
}

// UpdateClaude runs the image's official-installer wrapper with the shared Claude installation volume writable.
func UpdateClaude(ctx context.Context, image string, stdout, stderr io.Writer) error {
	return claudeInstallation.update(ctx, newUpdateClient(), image, stdout, stderr)
}

// UpdateCline runs the image's registry-verified installer with the shared Cline installation volume writable.
func UpdateCline(ctx context.Context, image string, stdout, stderr io.Writer) error {
	return clineInstallation.update(ctx, newUpdateClient(), image, stdout, stderr)
}

// UpdateOMP runs the image's digest-verified installer with the shared OMP installation volume writable.
func UpdateOMP(ctx context.Context, image string, stdout, stderr io.Writer) error {
	return ompInstallation.update(ctx, newUpdateClient(), image, stdout, stderr)
}

// newUpdateClient is an ordinary Docker client. Updates intentionally do not construct DockerLauncher: they
// need neither Git discovery nor the Linux/Sysbox session preflight. The maintenance container is Docker
// Desktop-compatible; Darwin compilation of the host binary remains tracked separately.
func newUpdateClient() *dockercli.Client {
	return dockercli.New("docker", dockercli.NewProcessRunner())
}

// update runs the product's updater in an ordinary attached maintenance container with only its installation
// volume writable. It deliberately uses no project, Git discovery, or Sysbox session state.
func (target installation) update(
	ctx context.Context,
	client *dockercli.Client,
	image string,
	stdout io.Writer,
	stderr io.Writer,
) error {
	request := dockercli.CreateRequest{
		Image:      image,
		Entrypoint: target.entrypoint,
		Volumes:    []dockercli.VolumeMount{{Source: target.volume, Target: target.root}},
	}
	if err := client.RunAttached(ctx, request, nil, stdout, stderr); err != nil {
		return fmt.Errorf("update %s: %w", target.product, err)
	}
	return nil
}
