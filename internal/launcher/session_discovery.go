package launcher

import (
	"context"
	"fmt"
	"slices"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
)

func sessionOwnershipLabels(hostUID int, projectRoot string) []dockercli.KeyValue {
	return slices.Concat(
		[]dockercli.KeyValue{{Key: managedLabel, Value: managedLabelValue}},
		ownershipLabels(hostUID, projectRoot),
	)
}

// findSession finds the worktree's session by its identity labels. The caller validates the inspected
// labels before acting on the container. More than one match is ambiguous and requires cleanup.
func findSession(
	ctx context.Context,
	client *dockercli.Client,
	hostUID int,
	projectRoot string,
) (dockercli.ContainerInspection, bool, error) {
	ids, err := client.ContainerIDsByLabels(ctx, sessionOwnershipLabels(hostUID, projectRoot))
	if err != nil || len(ids) == 0 {
		return dockercli.ContainerInspection{}, false, err
	}
	if len(ids) > 1 {
		return dockercli.ContainerInspection{}, false, fmt.Errorf(
			"multiple agents-safe sessions for worktree %q: %v; keep one and remove the others with `docker rm -f <id>`",
			projectRoot, ids,
		)
	}
	return client.Inspect(ctx, ids[0])
}
