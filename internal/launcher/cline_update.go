package launcher

import (
	"context"
	"io"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
)

const clineUpdateEntrypoint = "/usr/local/bin/cline-safe-update"

// UpdateCline runs the image's registry-verified installer with the shared Cline installation
// volume mounted read-write. It deliberately uses ordinary Docker and no project/session state.
func UpdateCline(ctx context.Context, image string, stdout, stderr io.Writer) error {
	client := dockercli.New("docker", dockercli.NewProcessRunner())
	return updateCline(ctx, client, image, stdout, stderr)
}

func updateCline(ctx context.Context, client *dockercli.Client, image string, stdout, stderr io.Writer) error {
	return updateInstallation(ctx, client, image, installation{
		product: "Cline", volume: ClineInstallationVolume, root: ClineInstallationRoot, entrypoint: clineUpdateEntrypoint,
	}, stdout, stderr)
}
