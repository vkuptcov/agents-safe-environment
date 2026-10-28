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

// updateInstallation runs the product's updater in an ordinary attached maintenance container with only its
// installation volume writable. It deliberately uses no project, Git discovery, or Sysbox session state.
func updateInstallation(
	ctx context.Context,
	client *dockercli.Client,
	image string,
	target installation,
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
