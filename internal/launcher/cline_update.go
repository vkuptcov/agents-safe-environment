package launcher

import (
	"context"
	"fmt"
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

func updateCline(
	ctx context.Context,
	client *dockercli.Client,
	image string,
	stdout io.Writer,
	stderr io.Writer,
) error {
	request := dockercli.CreateRequest{
		Image:      image,
		Entrypoint: clineUpdateEntrypoint,
		Volumes: []dockercli.VolumeMount{{
			Source: ClineInstallationVolume,
			Target: ClineInstallationRoot,
		}},
	}
	if err := client.RunAttached(ctx, request, nil, stdout, stderr); err != nil {
		return fmt.Errorf("update Cline: %w", err)
	}
	return nil
}
