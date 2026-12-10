package launcher

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/session"
)

const (
	sysboxRuntime        = "sysbox-runc"
	managedLabel         = "agents-safe.managed"
	projectPathLabel     = "agents-safe.project-path"
	hostUIDLabel         = "agents-safe.host-uid"
	managerProtocolLabel = "agents-safe.manager-protocol"
	dockerStorageLabel   = "agents-safe.docker-storage"
	gitBranchLabel       = "agents-safe.git-branch"
	codexHomeLabel       = "agents-safe.codex-home"
	claudeHomeLabel      = "agents-safe.claude-home"
	claudeConfigLabel    = "agents-safe.claude-config"
	clineHomeLabel       = "agents-safe.cline-home"
	personalSkillsLabel  = "agents-safe.personal-skills"
	goBuildCacheLabel    = "agents-safe.go-build-cache"
	goModulesCacheLabel  = "agents-safe.go-modules-cache"
	uvCacheLabel         = "agents-safe.uv-cache"
	managedLabelValue    = "true"

	containerStateTimeout   = 20 * time.Second
	containerPollInterval   = 50 * time.Millisecond
	containerCreateAttempts = 5

	// containerStopTimeout is how long Docker waits for a container to stop gracefully before
	// killing it. A relay sidecar has only sockets to release, so it needs no more.
	containerStopTimeout = 10 * time.Second
)

func (attempt *launchAttempt) acquireContainer(
	ctx context.Context,
) (string, error) {
	inspection, found, err := findSession(ctx, attempt.cli, attempt.docker.HostUID, attempt.plan.ProjectRoot)
	if err != nil {
		return "", err
	}
	if found {
		containerID, err := attempt.reuseSession(ctx, inspection)
		if err != nil || containerID != "" {
			return containerID, err
		}
	}

	// The channel decision needs nothing from the image, and a creation collision should not cost a build.
	if err := attempt.decideColdChannel(); err != nil {
		return "", err
	}
	if err := attempt.prepareImage(ctx); err != nil {
		return "", err
	}
	if err := attempt.resolveHostMCPImage(ctx); err != nil {
		return "", err
	}
	if err := materializeWorktreeRegistry(attempt.plan.WorktreeRegistryDir); err != nil {
		return "", err
	}
	if err := materializeLauncherConfigDir(attempt.plan.LauncherConfigDir); err != nil {
		return "", err
	}
	if err := materializeOMPLeaseDir(attempt.plan.OMPLeaseDir); err != nil {
		return "", err
	}
	if err := materializeOMPPluginsDir(attempt.plan.OMPPluginsDir); err != nil {
		return "", err
	}
	if err := materializeTmpfsTargets(attempt.plan.TmpfsMounts); err != nil {
		return "", err
	}
	if err := attempt.ensureDockerStorage(ctx); err != nil {
		return "", err
	}
	if err := attempt.warnConcurrentDockerStorage(ctx, attempt.plan.DockerStorage.Volume); err != nil {
		return "", err
	}
	ownership := sessionOwnershipLabels(attempt.docker.HostUID, attempt.plan.ProjectRoot)
	name := newSessionName(attempt.plan.SessionNamePrefix, attempt.projectKey)
	for count := 0; count < containerCreateAttempts; count++ {
		containerID, conflict, err := attempt.createSessionWithHostMCP(ctx, name)
		if err != nil {
			return "", err
		}
		if !conflict {
			attempt.containerName = name
			return containerID, nil
		}
		// Keep the name's occupant intact and discard only this attempt's relay resources.
		if err := attempt.discardHostMCPCandidate(ctx); err != nil {
			return "", err
		}
		inspection, found, err := attempt.cli.Inspect(ctx, name)
		if err != nil {
			return "", err
		}
		if !found {
			// Docker may have reserved the name before publishing the inspection.
			if err := waitForContainerPoll(ctx); err != nil {
				return "", err
			}
			continue
		}
		if label, got, mismatch := labelMismatch(inspection.Config.Labels, ownership); mismatch {
			return "", fmt.Errorf(
				"session container name %q is occupied by container %q with label %s=%q, expected %q",
				name, inspection.ID, label.Key, got, label.Value,
			)
		}
		containerID, err = attempt.reuseSession(ctx, inspection)
		if err != nil || containerID != "" {
			return containerID, err
		}
	}
	return "", fmt.Errorf("could not acquire session container name %q after %d attempts", name, containerCreateAttempts)
}

// reuseSession returns an empty ID if Docker removes the session while the launcher waits.
func (attempt *launchAttempt) reuseSession(ctx context.Context, inspection dockercli.ContainerInspection) (string, error) {
	if err := attempt.validateOwnership(inspection); err != nil {
		return "", err
	}
	attempt.containerName = inspection.Name
	if inspection.State.Running {
		if err := attempt.validateRunningFingerprint(inspection); err != nil {
			return "", err
		}
		if err := attempt.awaitSessionReady(ctx, inspection.ID); err != nil {
			return "", err
		}
		if err := attempt.reuseHostMCP(ctx, inspection); err != nil {
			return "", err
		}
		return inspection.ID, nil
	}
	containerID, err := attempt.waitForReusableOrReleased(ctx)
	if err != nil || containerID == "" {
		return "", err
	}
	if err := attempt.awaitSessionReady(ctx, containerID); err != nil {
		return "", err
	}
	if err := attempt.reuseHostMCPAfterWait(ctx); err != nil {
		return "", err
	}
	return containerID, nil
}

// materializeHostDirectory creates one cold-create host path and fails closed on anything that is not
// already a real directory. Lstat rather than Stat is deliberate: a symlink standing where the launcher
// expects a directory would redirect the mount, so it must be rejected instead of followed.
func materializeHostDirectory(label, path string, mode fs.FileMode) error {
	if err := os.Mkdir(path, mode); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create %s %q: %w", label, path, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect %s %q: %w", label, path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s %q is not a directory", label, path)
	}
	return nil
}

// materializeWorktreeRegistry creates the source of the unconditional read-only guard only after
// active-container reuse has been ruled out. Git discovery guarantees that the common Git directory
// already exists, so a single-directory create also fails closed when the expected topology changes.
func materializeWorktreeRegistry(registry string) error {
	if registry == "" {
		return nil
	}
	return materializeHostDirectory("protected worktree registry", registry, 0o755)
}

// materializeLauncherConfigDir creates an absent .agents-safe directory on cold creation. Without it the
// read-only mount would have no source, and an agent could create the directory in the writable worktree.
func materializeLauncherConfigDir(dir string) error {
	if dir == "" {
		return nil
	}
	return materializeHostDirectory("launcher configuration", dir, 0o755)
}

// materializeOMPLeaseDir creates the launcher-derived OMP session-lease directory and its parent with mode 0700,
// each only when missing. Host OMP may already own the parent with other modes and live sockets, so an existing
// directory keeps its mode and siblings are never touched. Lstat rejects a symlink standing in either component,
// which would redirect the read-write bind.
func materializeOMPLeaseDir(dir string) error {
	if dir == "" {
		return nil
	}
	for _, path := range []string{filepath.Dir(dir), dir} {
		if err := materializeHostDirectory("OMP session lease directory", path, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// materializeOMPPluginsDir creates a missing host ~/.omp/plugins with mode 0700, so an OMP host that never installed a
// plugin still keeps the plugins a session installs.
func materializeOMPPluginsDir(dir string) error {
	if dir == "" {
		return nil
	}
	return materializeHostDirectory("OMP plugins directory", dir, 0o700)
}

// materializeTmpfsTargets creates only heuristic-selected mountpoints and only on the cold-create path.
// The empty directory remains on the host, while Docker and privileged bootstrap cover it with session tmpfs.
func materializeTmpfsTargets(mounts []launchplan.TmpfsMount) error {
	for _, mount := range mounts {
		if !mount.CreateTarget {
			continue
		}
		if err := materializeHostDirectory("proactive tmpfs target", mount.Target, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func waitForContainerPoll(ctx context.Context) error {
	timer := time.NewTimer(containerPollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// createContainer creates the session container. It is the only path that does so, which is why the
// explicit-runtime invariant is enforced here: BuildCreateArgs now accepts an empty runtime so the
// relay sidecar can take the Docker default, and the launcher must never compensate for missing
// Sysbox by silently falling back to it.
func (attempt *launchAttempt) createContainer(
	ctx context.Context,
	name string,
) (string, bool, error) {
	request, err := attempt.docker.buildCreateRequest(
		attempt.plan, attempt.image, name, attempt.hostMCP, attempt.launchFingerprint,
		attempt.keepContainer,
	)
	if err != nil {
		return "", false, err
	}
	// Both containers must come from one immutable image, so a resolved ID supersedes the reference.
	if attempt.hostMCPImageID != "" {
		request.Image = attempt.hostMCPImageID
	}
	if request.Runtime == "" {
		return "", false, errors.New("session container must be created with an explicit runtime")
	}
	return attempt.cli.Create(ctx, request)
}

// inspectOwnedContainer rechecks the selected container and its ownership during lifecycle polling.
func (attempt *launchAttempt) inspectOwnedContainer(
	ctx context.Context,
) (dockercli.ContainerInspection, bool, error) {
	inspection, found, err := attempt.cli.Inspect(ctx, attempt.containerName)
	if err != nil || !found {
		return dockercli.ContainerInspection{}, false, err
	}
	if err := attempt.validateOwnership(inspection); err != nil {
		return dockercli.ContainerInspection{}, false, err
	}
	return inspection, true, nil
}

// validateOwnership checks the exact session identity and manager protocol.
func (attempt *launchAttempt) validateOwnership(inspection dockercli.ContainerInspection) error {
	ownership := append(
		sessionOwnershipLabels(attempt.docker.HostUID, attempt.plan.ProjectRoot),
		dockercli.KeyValue{Key: managerProtocolLabel, Value: session.ProtocolVersion},
	)
	if label, got, mismatch := labelMismatch(inspection.Config.Labels, ownership); mismatch {
		return fmt.Errorf(
			"container %s has label %s=%q, expected %q; refusing session reuse",
			inspection.ID,
			label.Key,
			got,
			label.Value,
		)
	}
	return nil
}

// labelMismatch returns the first expected label whose value differs in labels, with its actual value.
func labelMismatch(labels map[string]string, expected []dockercli.KeyValue) (dockercli.KeyValue, string, bool) {
	for _, label := range expected {
		if got := labels[label.Key]; got != label.Value {
			return label, got, true
		}
	}
	return dockercli.KeyValue{}, "", false
}

// validateRunningFingerprint is the sole creation-time reuse predicate after ownership and protocol checks.
// It is a pure predicate that polling callers re-run freely: --force-exec tolerates a mismatch here, while
// the one-time adoption warning and skipped host-MCP reconciliation happen at the reuse site.
func (attempt *launchAttempt) validateRunningFingerprint(inspection dockercli.ContainerInspection) error {
	if attempt.forcedFingerprintMismatch(inspection) || !attempt.fingerprintMismatch(inspection) {
		return nil
	}
	return &launchConfigMismatchError{
		containerName:     attempt.containerName,
		containerID:       inspection.ID,
		projectRoot:       attempt.plan.ProjectRoot,
		running:           inspection.Config.Labels[launchConfigLabel],
		requested:         attempt.launchFingerprint,
		persistent:        !inspection.State.Running && !inspection.HostConfig.AutoRemove,
		storageDifference: attempt.storageDifference(inspection),
	}
}

// fingerprintMismatch reports whether the running container's creation fingerprint differs from this launch.
func (attempt *launchAttempt) fingerprintMismatch(inspection dockercli.ContainerInspection) bool {
	return inspection.Config.Labels[launchConfigLabel] != attempt.launchFingerprint
}

// forcedFingerprintMismatch reports whether --force-exec is adopting this running container despite a mismatch.
func (attempt *launchAttempt) forcedFingerprintMismatch(inspection dockercli.ContainerInspection) bool {
	return attempt.forceExec && attempt.fingerprintMismatch(inspection)
}

func (attempt *launchAttempt) waitForReusableOrReleased(
	ctx context.Context,
) (string, error) {
	waitContext, cancel := context.WithTimeout(ctx, containerStateTimeout)
	defer cancel()
	ticker := time.NewTicker(containerPollInterval)
	defer ticker.Stop()
	for {
		inspection, found, err := attempt.inspectOwnedContainer(waitContext)
		if err != nil {
			return "", err
		}
		if !found {
			return "", nil
		}
		if inspection.State.Running {
			if err := attempt.validateRunningFingerprint(inspection); err != nil {
				return "", err
			}
			return inspection.ID, nil
		}
		if !inspection.HostConfig.AutoRemove {
			// A stopped container without auto-removal is not Docker's removal in progress: it is a
			// persistent session that stays stopped until something starts it. Waiting would only
			// time out, so it is restarted here and handed back as a running container.
			return attempt.restartContainer(ctx, inspection)
		}
		select {
		case <-waitContext.Done():
			return "", fmt.Errorf(
				"wait for managed container %q state %q: %w",
				attempt.containerName,
				inspection.State.Status,
				waitContext.Err(),
			)
		case <-ticker.C:
		}
	}
}

func (attempt *launchAttempt) containerStoppedAfterExec(
	ctx context.Context,
) (bool, error) {
	inspection, found, err := attempt.inspectOwnedContainer(ctx)
	if err != nil {
		return false, err
	}
	if !found {
		return true, nil
	}
	if inspection.State.Running {
		if err := attempt.validateRunningFingerprint(inspection); err != nil {
			return false, err
		}
		return false, nil
	}
	if !inspection.HostConfig.AutoRemove {
		// The persistent session shut down under the exec. The replacement acquisition restarts it.
		return true, nil
	}
	containerID, err := attempt.waitForReusableOrReleased(ctx)
	return containerID == "" && err == nil, err
}

// restartContainer starts a stopped persistent session after the same ownership and fingerprint
// checks a running one passes, and returns it as a running container for the caller's readiness
// and host-MCP reuse steps. Forwarding resources are rebuilt first, in cold-create order, because
// the session's channel bind mount must have a source before Docker starts it.
//
// The restart is driven by the container's own removal policy, not by this launch's option: a
// container created with keep_container persists until removed, and the notice names the command
// that discards it.
func (attempt *launchAttempt) restartContainer(
	ctx context.Context,
	inspection dockercli.ContainerInspection,
) (string, error) {
	if err := attempt.validateRunningFingerprint(inspection); err != nil {
		return "", err
	}
	fmt.Fprintf(
		attempt.docker.Stderr,
		"restarting persistent session container %q (ID %q); it was created with keep_container and "+
			"persists until `docker rm %s`\n",
		attempt.containerName, inspection.ID, attempt.containerName,
	)
	if err := attempt.warnConcurrentDockerStorage(ctx, dockerStorageVolume(inspection)); err != nil {
		return "", err
	}
	if err := attempt.prepareHostMCPRestart(ctx, inspection); err != nil {
		return "", err
	}
	// The directory is untracked and empty when the worktree had none, so a host `git clean -fd` can remove it
	// while the session is stopped, and Docker would then fail to start on the missing bind source.
	if err := materializeLauncherConfigDir(attempt.plan.LauncherConfigDir); err != nil {
		return "", err
	}
	if err := materializeOMPLeaseDir(attempt.plan.OMPLeaseDir); err != nil {
		return "", err
	}
	if err := materializeOMPPluginsDir(attempt.plan.OMPPluginsDir); err != nil {
		return "", err
	}
	if err := attempt.cli.Start(ctx, inspection.ID); err != nil {
		return "", err
	}
	return inspection.ID, nil
}

// ensureDockerStorage creates the selected named volume before the first creation attempt. Docker would
// create it implicitly with the mount, but only an explicit create carries the labels that keep retained
// storage discoverable and attributable after its session is gone.
func (attempt *launchAttempt) ensureDockerStorage(ctx context.Context) error {
	return attempt.cli.EnsureVolume(ctx, attempt.plan.DockerStorage.Volume, attempt.storageVolumeLabels())
}

// warnConcurrentDockerStorage names other running containers that mount the storage volume this launch is about to
// start a daemon on. A second daemon on one data-root blocks on the first one's metadata locks and the session fails
// with only an exec exit status; concurrent use is the developer's call, so the launch is never refused.
func (attempt *launchAttempt) warnConcurrentDockerStorage(ctx context.Context, volume string) error {
	if volume == "" {
		return nil
	}
	names, err := attempt.cli.RunningContainersUsingVolume(ctx, volume)
	if err != nil {
		return err
	}
	var others []string
	for _, name := range names {
		if name != attempt.containerName {
			others = append(others, strconv.Quote(name))
		}
	}
	if len(others) == 0 {
		return nil
	}
	fmt.Fprintf(
		attempt.docker.Stderr,
		"warning: nested Docker storage volume %q is already used by running container(s) %s; independent "+
			"daemons sharing one data-root are unsupported and may fail to start or corrupt its metadata\n",
		volume, strings.Join(others, ", "),
	)
	return nil
}

// dockerStorageVolume names the volume an inspected session mounts at the nested Docker data-root.
func dockerStorageVolume(inspection dockercli.ContainerInspection) string {
	for _, mount := range inspection.Mounts {
		if mount.Destination == launchplan.DockerDataRoot {
			return mount.Name
		}
	}
	return ""
}

func (attempt *launchAttempt) storageVolumeLabels() []dockercli.KeyValue {
	storage := attempt.plan.DockerStorage
	labels := []dockercli.KeyValue{
		{Key: managedLabel, Value: managedLabelValue},
		{Key: dockerStorageLabel, Value: string(storage.Mode)},
	}
	// Host-wide storage has no project or user identity, so it is deliberately left unattributed.
	if storage.ProjectRoot != "" {
		labels = append(labels, ownershipLabels(attempt.docker.HostUID, storage.ProjectRoot)...)
	}
	if storage.Branch != "" {
		labels = append(labels, dockercli.KeyValue{Key: gitBranchLabel, Value: storage.Branch})
	}
	return labels
}

func (attempt *launchAttempt) storageDifference(inspection dockercli.ContainerInspection) string {
	if volume := dockerStorageVolume(inspection); volume != "" && volume != attempt.plan.DockerStorage.Volume {
		return attempt.plan.DockerStorage.Describe(volume)
	}
	return ""
}
