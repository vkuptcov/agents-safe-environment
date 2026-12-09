package launcher

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

const (
	launchConfigLabel = "agents-safe.launch-config"
	// Version 10 stops hashing the host endpoint set, which grows after creation, and renames the switch input
	// to carry "forwarding disabled": the switch or an omitted channel role.
	//
	// Version 11 adds the OMP installation volume, the omp_state role, and its launcher-derived session-lease bind.
	//
	// Version 12 adds the omp_plugins role, sharing the host plugin registry and cache with sessions.
	launchConfigSchemaVersion = 12
)

// launchFingerprintInput is deliberately an ordered struct: maps and TOML bytes would make an
// otherwise-identical creation contract depend on incidental encoding details.
type launchFingerprintInput struct {
	DockerStorage       projectenv.DockerStorageMode `json:"docker_storage"`
	DockerStorageVolume string                       `json:"docker_storage_volume"`
	SchemaVersion       int                          `json:"schema_version"`
	ImageReference      string                       `json:"image_reference"`
	ImageOverride       bool                         `json:"image_override"`
	Mounts              []fingerprintMount           `json:"mounts"`
	NoHostPorts         bool                         `json:"no_host_ports"`
	UseHostPythonVenv   bool                         `json:"use_host_python_venv"`
	DependencyCaches    []fingerprintDependencyCache `json:"dependency_caches"`
	TmpfsMounts         []fingerprintTmpfsMount      `json:"tmpfs_mounts"`
}

type fingerprintTmpfsMount struct {
	Target string `json:"target"`
	Mode   string `json:"mode"`
	// Owned selects the ownership and executability the container applies to this mask, both of which
	// are fixed at creation. It is a payload field rather than derived state so that a target upgraded
	// to a virtual environment after creation fails the reuse predicate instead of keeping the
	// root-owned, non-executable mask of the running session.
	Owned bool `json:"owned"`
}

type fingerprintDependencyCache struct {
	Kind           string `json:"kind"`
	PhysicalSource string `json:"physical_source"`
	EnvironmentKey string `json:"environment_key"`
}

type fingerprintMount struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
}

// creationFingerprint returns the versioned creation-time identity of one requested session. It
// intentionally excludes the endpoint set, command argv, working directory, logical roles, comments, image IDs, and
// the random host-MCP generation path.
func creationFingerprint(
	plan launchplan.Plan,
	image string,
	imageOverride bool,
	forwardingDisabled bool,
	useHostPythonVenv bool,
) (string, error) {
	mounts := make([]fingerprintMount, 0, len(plan.Mounts))
	for _, mount := range plan.Mounts {
		mounts = append(mounts, fingerprintMount{
			Source: mount.Source, Target: mount.Target, ReadOnly: mount.ReadOnly,
		})
	}
	caches := make([]fingerprintDependencyCache, 0, len(plan.DependencyCaches))
	for _, cache := range plan.DependencyCaches {
		environmentKey, err := cache.EnvironmentKey()
		if err != nil {
			return "", err
		}
		caches = append(caches, fingerprintDependencyCache{
			Kind: string(cache.Kind), PhysicalSource: cache.Source, EnvironmentKey: environmentKey,
		})
	}
	tmpfsMounts := make([]fingerprintTmpfsMount, 0, len(plan.TmpfsMounts))
	for _, mount := range plan.TmpfsMounts {
		// CreateTarget is deliberately excluded: it records one-time host materialization. Once the
		// empty directory exists, the requested container mount remains exactly the same.
		tmpfsMounts = append(tmpfsMounts, fingerprintTmpfsMount{
			Target: mount.Target, Mode: mount.Mode, Owned: mount.Owned,
		})
	}

	encoded, err := json.Marshal(launchFingerprintInput{
		DockerStorage:       plan.DockerStorage.Mode,
		DockerStorageVolume: plan.DockerStorage.Volume,
		SchemaVersion:       launchConfigSchemaVersion,
		ImageReference:      image,
		ImageOverride:       imageOverride,
		Mounts:              mounts,
		NoHostPorts:         forwardingDisabled,
		UseHostPythonVenv:   useHostPythonVenv,
		DependencyCaches:    caches,
		TmpfsMounts:         tmpfsMounts,
	})
	if err != nil {
		return "", fmt.Errorf("encode launch fingerprint: %w", err)
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

type launchConfigMismatchError struct {
	containerName string
	containerID   string
	projectRoot   string
	running       string
	requested     string
	// persistent marks a stopped container that Docker will not remove, so the hint can name the
	// command that discards it and lets the next launch create a fresh one.
	persistent        bool
	storageDifference string
}

func (err *launchConfigMismatchError) Error() string {
	message := fmt.Sprintf(
		"managed session container %q (ID %q) for worktree %q has creation fingerprint %q, "+
			"but this launch resolved %q; "+
			"finish the active session before retrying, then relaunch, or pass --force-exec "+
			"to execute in the existing container with its current creation-time configuration",
		err.containerName, err.containerID, err.projectRoot, err.running, err.requested,
	)
	if err.storageDifference != "" {
		message += "; " + err.storageDifference
	}
	if err.persistent {
		message += fmt.Sprintf(
			"; the container is stopped and persistent, so `docker rm %s` discards it and lets this launch create a new one",
			err.containerName,
		)
	}
	return message
}
