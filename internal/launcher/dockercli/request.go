// Package dockercli performs typed container operations through the host Docker CLI.
package dockercli

// KeyValue is one ordered Docker label or environment entry.
type KeyValue struct {
	Key   string
	Value string
}

// Mount is one bind mount already selected and validated by the launcher.
type Mount struct {
	Source   string
	Target   string
	ReadOnly bool
}

// VolumeMount is one Docker named-volume mount selected by the launcher.
type VolumeMount struct {
	Source   string
	Target   string
	ReadOnly bool
}

// TmpfsMount is one container-local filesystem mount selected by the launcher.
// It intentionally has no host source and disappears with the container.
type TmpfsMount struct {
	Target string
	Mode   string
	// Exec allows executable mappings on this mount. It marks Python virtual-environment masks,
	// whose native extension modules the dynamic loader must map with PROT_EXEC, and never generic
	// scratch tmpfs.
	Exec bool
}

// CreateRequest contains the Docker-specific inputs for one container run.
//
// It describes two roles. The session container carries an explicit Runtime and WorkingDir and no
// Command, so Docker appends the image's default. The relay sidecar carries a Command, the host
// network namespace, and every confinement below, and takes the Docker default runtime.
//
// Runtime is optional here rather than required, which the session container's own builder
// compensates for: the invariant that only the sidecar may take the Docker default is enforced where
// session containers are created, not in this shared argv builder.
type CreateRequest struct {
	Image string
	// Name is required for detached managed containers and optional for attached maintenance runs.
	Name string
	// Runtime is the explicit Docker runtime. Empty selects the Docker default, which only the relay
	// sidecar may do.
	Runtime string
	// WorkingDir is empty for a container that has no project directory to enter.
	WorkingDir string
	// User is the numeric uid:gid the container process runs as. Empty keeps the image's user.
	User string
	// NetworkMode is a Docker network attachment spec for the session's bridge endpoint,
	// "host" for the relay sidecar, or empty for maintenance containers.
	NetworkMode string
	// ReadOnlyRootfs makes the container's root filesystem read-only.
	ReadOnlyRootfs bool
	// CapDrop lists capabilities to drop; "ALL" drops every one.
	CapDrop []string
	// SecurityOpt lists Docker security options, such as no-new-privileges.
	SecurityOpt []string
	Labels      []KeyValue
	Environment []KeyValue
	Mounts      []Mount
	Tmpfs       []TmpfsMount
	Volumes     []VolumeMount
	// Entrypoint overrides the image entrypoint. Empty preserves it.
	Entrypoint string
	// Command replaces the image's default command. Empty preserves it.
	Command []string
	// KeepContainer creates the container without Docker's automatic `--rm` removal, so it remains
	// after it stops and a later launch can start it again.
	KeepContainer bool
}

// ExecRequest contains the Docker-specific inputs for one command in an existing container.
type ExecRequest struct {
	ContainerID string
	User        string
	WorkingDir  string
	Environment []KeyValue
	Command     []string
	Interactive bool
	AllocateTTY bool
}

// BuildRequest contains the transport inputs for one project-image build. The launcher owns all
// policy: this type only preserves the already-selected tag, base reference, and fixed context as
// separate Docker argv values. Docker uses the validated context's default Dockerfile.
type BuildRequest struct {
	Tag       string
	BaseImage string
	Context   string
}

// ImageInspection is the image subset used to validate a built project image and to pin the host MCP image by ID.
type ImageInspection struct {
	ID           string `json:"Id"`
	Architecture string `json:"Architecture"`
	Config       struct {
		User        string            `json:"User"`
		Entrypoint  []string          `json:"Entrypoint"`
		Command     []string          `json:"Cmd"`
		Environment []string          `json:"Env"`
		Labels      map[string]string `json:"Labels"`
	} `json:"Config"`
}

// ContainerInspection is the subset of Docker inspect state used by launcher lifecycle policy.
type ContainerInspection struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
	// Image is the immutable content ID this container was created from. On reuse it is
	// authoritative: a replacement sidecar must match the already-running session rather than a
	// mutable tag that may have moved since.
	Image  string `json:"Image"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	// HostConfig.AutoRemove is the creation-time removal policy. A stopped container with it set is
	// Docker's asynchronous removal in progress; without it, the container persists until removed.
	HostConfig struct {
		AutoRemove bool `json:"AutoRemove"`
	} `json:"HostConfig"`
	State struct {
		Running bool   `json:"Running"`
		Status  string `json:"Status"`
	} `json:"State"`
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress string `json:"IPAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}
