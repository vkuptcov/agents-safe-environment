package launcher

import (
	"context"
	"io"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
)

const codexUpdateEntrypoint = "/usr/local/bin/codex-safe-update"

// UpdateCodex runs the image's official-installer wrapper with the shared installation volume
// writable. It intentionally does not construct DockerLauncher: updates need neither Git discovery
// nor the Linux/Sysbox session preflight. The maintenance container is Docker Desktop-compatible;
// Darwin compilation of the host binary remains tracked separately.
func UpdateCodex(ctx context.Context, image string, stdout, stderr io.Writer) error {
	client := dockercli.New("docker", dockercli.NewProcessRunner())
	return updateCodex(ctx, client, image, stdout, stderr)
}

func updateCodex(ctx context.Context, client *dockercli.Client, image string, stdout, stderr io.Writer) error {
	return updateInstallation(ctx, client, image, installation{
		product: "Codex", volume: CodexInstallationVolume, root: CodexInstallationRoot, entrypoint: codexUpdateEntrypoint,
	}, stdout, stderr)
}
