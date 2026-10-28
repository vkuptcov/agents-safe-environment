package launcher

import (
	"context"
	"io"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
)

const claudeUpdateEntrypoint = "/usr/local/bin/claude-safe-update"

// UpdateClaude runs the image's official-installer wrapper with the shared Claude installation
// volume mounted read-write. It deliberately uses ordinary Docker and no project/session state.
func UpdateClaude(ctx context.Context, image string, stdout, stderr io.Writer) error {
	client := dockercli.New("docker", dockercli.NewProcessRunner())
	return updateClaude(ctx, client, image, stdout, stderr)
}

func updateClaude(ctx context.Context, client *dockercli.Client, image string, stdout, stderr io.Writer) error {
	return updateInstallation(ctx, client, image, installation{
		product: "Claude Code", volume: ClaudeInstallationVolume, root: ClaudeInstallationRoot, entrypoint: claudeUpdateEntrypoint,
	}, stdout, stderr)
}
