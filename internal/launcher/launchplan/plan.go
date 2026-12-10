// Package launchplan builds the validated filesystem contract passed from Git discovery to host
// container orchestration.
package launchplan

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// Options are the per-launch choices the CLI resolves and the launcher applies. They live here, in
// the package both the CLI scaffold and the launcher already import, so neither has to depend on the
// other to name them.
type Options struct {
	// ForceExec permits docker exec into an owned, protocol-compatible running container even when
	// its immutable creation fingerprint differs. The existing container remains unchanged.
	ForceExec bool
	// ImageOverride records explicit --image intent. Its value is independent of the selected image:
	// supplying the default reference still deliberately bypasses project-environment discovery.
	ImageOverride bool
	// NoHostPorts disables every host forward: no product MCP configuration read, no port endpoint, no
	// forwarders, no mount, and no relay. It selects creation-time state and so cannot narrow a session
	// that already forwards.
	NoHostPorts bool
	// HostPorts are the host loopback ports resolved from configuration; each becomes a relay endpoint. The
	// zero value forwards no port.
	HostPorts []projectenv.HostPort
	// HostPortsBuiltin reports that HostPorts is the built-in default rather than a [host_ports] section. The
	// launcher then drops the port instead of failing when it cannot be forwarded.
	HostPortsBuiltin bool
	// UseHostPythonVenv exposes project-local host Python virtual environments instead of masking them.
	// It selects creation-time state and must match for active-container reuse.
	UseHostPythonVenv bool
	// KeepContainer creates the session container without Docker's automatic removal, so it persists
	// after idle shutdown and a later launch restarts it. It selects creation-time behavior only:
	// whether an existing container persists is read from its own Docker state, not from this option.
	KeepContainer bool
}

// Overrides records only launcher flags explicitly present in argv. The resolver applies these after loading the
// project file, preserving a configured false value when --no-host-ports is omitted.
type Overrides struct {
	DockerStorage             string
	DockerStorageOverride     bool
	Image                     string
	ImageOverride             bool
	NoHostPorts               bool
	NoHostPortsOverride       bool
	UseHostPythonVenv         bool
	UseHostPythonVenvOverride bool
	KeepContainer             bool
	KeepContainerOverride     bool
}

// BindMount describes one host path exposed to the Sysbox container through a Docker bind mount.
type BindMount struct {
	// Source is the validated absolute path on the host. Launcher-derived sources are canonical;
	// configured sources retain their exact spelling after symlink-aware safety validation.
	Source string
	// Target is the absolute path inside the container. It normally equals Source so Git and
	// nested Docker continue to see the same project paths as the host.
	Target string
	// ReadOnly prevents writes through this mount when true.
	ReadOnly bool
}

// TmpfsMount describes one container-local writable filesystem with no host source.
type TmpfsMount struct {
	Target string
	Mode   string
	// CreateTarget records that cold-container creation must materialize an empty host mountpoint.
	// It is transient launch work, not part of the container or fingerprint contract.
	CreateTarget bool
	// Owned marks Python virtual-environment masks, which the user populates and expects to own, and
	// never generic scratch tmpfs. Privileged bootstrap chowns such a mount to the host user and gives
	// it a user-appropriate mode, and both mount paths make it executable so the dynamic loader can map
	// native extension modules. Unlike CreateTarget it is a creation-fingerprint input, because it
	// selects container state that only a new container can apply.
	Owned bool
}

// Plan is the validated filesystem contract passed from Git-project discovery to the launcher.
// It identifies the managed worktree, preserves the caller's working directory, and restricts the host
// paths bind-mounted into the container.
type Plan struct {
	// DockerStorage is the immutable nested Docker storage selection for this launch.
	DockerStorage DockerStorage
	// ProjectRoot is the canonical root of the selected Git worktree. The launcher uses it as the
	// stable identity when it creates or reuses that worktree's managed container.
	ProjectRoot string
	// SessionNamePrefix is the readable project and branch part of a new container's name.
	SessionNamePrefix string
	// WorkingDir is the canonical caller directory within ProjectRoot. The launcher passes it to
	// Docker as the container's working directory.
	WorkingDir string
	// Mounts is the ordered, normalized set of host bind mounts for the container. Ordering
	// preserves the linked-worktree policy: a narrow writable Git mount follows its read-only parent.
	Mounts []BindMount
	// Provenance records the logical roles each normalized physical mount satisfies.
	Provenance []MountProvenance
	// HostMCPChannel reports whether the validated logical host_mcp_channel role is present.
	HostMCPChannel bool
	// DependencyCaches keeps cache identity distinct from generic mount normalization. Source is the
	// symlink-resolved host bind source; Target is the configured tool-visible container path.
	DependencyCaches []DependencyCache
	// TmpfsMounts are the complete ordered container-local filesystems selected by project configuration,
	// root Python-project detection, and Python virtual-environment discovery.
	TmpfsMounts []TmpfsMount
	// WorktreeRegistryDir is the launcher-derived host directory mounted read-only to protect linked-worktree
	// administrative metadata. Cold creation materializes it when absent; it is already represented in Mounts
	// and therefore needs no separate fingerprint field.
	WorktreeRegistryDir string
	// LauncherConfigDir is the active worktree's .agents-safe directory, mounted read-only at the same path so
	// an agent working in the writable worktree cannot edit what the next host launch reads. Cold creation
	// materializes it when absent; it is already represented in Mounts.
	LauncherConfigDir string
	// OMPLeaseDir is the host directory behind the read-write session-lease bind that exists only with omp_state.
	// OMP keeps its live session leases there, beside the agent directory rather than inside it. Cold creation and
	// restart materialize it with mode 0700; it is already represented in Mounts.
	OMPLeaseDir string
	// OMPPluginsDir is the host source of the omp_plugins bind, which may not exist yet; cold creation and restart
	// create it. It is already represented in Mounts.
	OMPPluginsDir string
}

// DependencyCache is the ordered, validated dependency-cache routing contract.
type DependencyCache struct {
	Kind   projectenv.DependencyCacheKind
	Source string
	Target string
}

// EnvironmentKey returns the managed variable for this cache kind.
func (cache DependencyCache) EnvironmentKey() (string, error) {
	switch cache.Kind {
	case projectenv.DependencyCacheGoBuild:
		return "GOCACHE", nil
	case projectenv.DependencyCacheGoModules:
		return "GOMODCACHE", nil
	case projectenv.DependencyCacheUV:
		return "UV_CACHE_DIR", nil
	default:
		return "", fmt.Errorf("unsupported dependency cache kind %q", cache.Kind)
	}
}

// MountProvenance traces one physical bind to the logical roles that required it.
type MountProvenance struct {
	Mount BindMount
	Roles []projectenv.MountRole
}

// Degradation reports an omitted optional role. The public command decides whether its warning applies.
type Degradation struct {
	Role projectenv.MountRole
}

// UnavailableRoleError reports a configured role that the host default does not provide. It is a type so a
// caller can append the host-specific cause without parsing the message.
type UnavailableRoleError struct {
	Role projectenv.MountRole
}

func (err *UnavailableRoleError) Error() string {
	return fmt.Sprintf("mount role %q is unavailable in this host default", err.Role)
}

// Resolution is the role-validated physical launch plan and its optional-role degradations.
type Resolution struct {
	Plan         Plan
	Degradations []Degradation
}

// degradableRoleOrder is the canonical order of the optional roles the resolver may report as omitted. Resolve
// lists Degradations in this order, and the CLI prints them as gap items in the order it receives them.
var degradableRoleOrder = []projectenv.MountRole{
	projectenv.RoleHostGitConfig,
	projectenv.RoleCodexHome,
	projectenv.RoleClaudeHome,
	projectenv.RoleClaudeConfig,
	projectenv.RoleClineState,
	projectenv.RoleOMPState,
	projectenv.RoleOMPPlugins,
	projectenv.RolePersonalSkills,
	projectenv.RoleHostMCPChannel,
}

// DegradationMessage returns the operator-facing warning text for an omitted optional role. It lives
// here, beside the role constants, so the generic CLI never spells out role names or warning text.
func DegradationMessage(role projectenv.MountRole) string {
	switch role {
	case projectenv.RoleHostGitConfig:
		return "mount role \"host_git_config\" is omitted; host Git identity and includes are unavailable"
	case projectenv.RoleCodexHome:
		return "mount role \"codex_home\" is omitted; host Codex state is unavailable; using ephemeral state"
	case projectenv.RoleClaudeHome:
		return "mount role \"claude_home\" is omitted; host Claude Code state is unavailable; using ephemeral state"
	case projectenv.RoleClaudeConfig:
		return "mount role \"claude_config\" is omitted; host Claude Code global configuration is unavailable"
	case projectenv.RoleClineState:
		return "mount role \"cline_state\" is omitted; host Cline state is unavailable; using ephemeral state"
	case projectenv.RoleOMPState:
		return "mount role \"omp_state\" is omitted; host OMP state is unavailable; using ephemeral state"
	case projectenv.RoleOMPPlugins:
		return "mount role \"omp_plugins\" is omitted; host OMP plugins are unavailable"
	case projectenv.RolePersonalSkills:
		return "mount role \"personal_skills\" is omitted; personal skills are unavailable"
	case projectenv.RoleHostMCPChannel:
		return "mount role \"host_mcp_channel\" is omitted; host MCP forwarding is disabled"
	default:
		return fmt.Sprintf("mount role %q is omitted", role)
	}
}

// MountForRole returns the physical bind that satisfies one retained filesystem role.
func (plan Plan) MountForRole(role projectenv.MountRole) (BindMount, bool) {
	for _, provenance := range plan.Provenance {
		for _, candidate := range provenance.Roles {
			if candidate == role {
				return provenance.Mount, true
			}
		}
	}
	return BindMount{}, false
}

// HostPathForRole maps a fixed container path to its host path through the bind that carries the role.
// Normalization may absorb a role into an ancestor bind, so the bind's source is not the role's own directory;
// the container path is made relative to the bind's target and joined to its source. It reports false when the
// role is absent or the path lies outside the carrying bind.
func (plan Plan) HostPathForRole(role projectenv.MountRole, containerPath string) (string, bool) {
	mount, found := plan.MountForRole(role)
	if !found {
		return "", false
	}
	relative, err := filepath.Rel(mount.Target, containerPath)
	if err != nil || !filepath.IsLocal(relative) {
		return "", false
	}
	return filepath.Join(mount.Source, relative), true
}

type rolePolicy struct {
	required bool
	// createdOnLaunch marks a role whose host source may not exist at resolution: cold creation and restart create
	// it, so validation takes the absent source as its own physical path.
	createdOnLaunch bool
}

var managedRolePolicies = map[projectenv.MountRole]rolePolicy{
	projectenv.RoleHostGitConfig:   {},
	projectenv.RolePrimaryCheckout: {required: true},
	projectenv.RoleCommonGitDir:    {required: true},
	projectenv.RoleWorktree:        {required: true},
	projectenv.RoleCodexHome:       {},
	projectenv.RoleClaudeHome:      {},
	projectenv.RoleClaudeConfig:    {},
	projectenv.RoleClineState:      {},
	projectenv.RoleOMPState:        {},
	projectenv.RoleOMPPlugins:      {createdOnLaunch: true},
	projectenv.RolePersonalSkills:  {},
	projectenv.RoleHostMCPChannel:  {},
}

// hostOMPLeaseDir returns the session-lease directory host OMP uses. The role target is the host path
// <home>/.omp/agent, because the container home is the host home path. Host OMP derives the directory from ~/.omp
// itself, never from the agent directory, so a symlinked ~/.omp/agent must not move it beside the link target.
func hostOMPLeaseDir(agentTarget string) (string, error) {
	canonical, err := HostOMPRoot(filepath.Dir(agentTarget))
	if err != nil {
		return "", err
	}
	return filepath.Join(canonical, "run", "session-owners"), nil
}

// HostOMPRoot canonicalizes the host ~/.omp. Host OMP derives its lease and plugin directories from it, never from a
// symlinked agent directory, so every derived host source must start here.
func HostOMPRoot(root string) (string, error) {
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve host OMP directory %q: %w", root, err)
	}
	return canonical, nil
}

// Resolve validates the typed logical mount snapshot and converts it into an ordered physical plan. Defaults define
// the host-specific identity of every managed role; comments are documentation and do not affect comparison.
func Resolve(
	project gitproject.Project,
	defaults projectenv.ProjectConfig,
	config projectenv.ProjectConfig,
) (Resolution, error) {
	return ResolveWithHostHome(project, defaults, config, "")
}

// ResolveWithHostHome additionally applies the cache trust boundary that depends on the invoking host home.
func ResolveWithHostHome(
	project gitproject.Project,
	defaults projectenv.ProjectConfig,
	config projectenv.ProjectConfig,
	hostHome string,
) (Resolution, error) {
	if err := validateWorkingDirectory(project.RequestedDir, project.WorktreeRoot); err != nil {
		return Resolution{}, err
	}
	if err := projectenv.Validate(defaults); err != nil {
		return Resolution{}, fmt.Errorf("validate project defaults: %w", err)
	}
	if err := projectenv.Validate(config); err != nil {
		return Resolution{}, fmt.Errorf("validate project config: %w", err)
	}

	defaultRoles, err := managedRoleMap(defaults.Common.Mounts, "default")
	if err != nil {
		return Resolution{}, err
	}
	configRoles, err := managedRoleMap(config.Common.Mounts, "config")
	if err != nil {
		return Resolution{}, err
	}
	for role, policy := range managedRolePolicies {
		defaultMount, defaultPresent := defaultRoles[role]
		mount, present := configRoles[role]
		if policy.required && !defaultPresent {
			return Resolution{}, fmt.Errorf("default configuration omits required mount role %q", role)
		}
		if policy.required && !present {
			return Resolution{}, fmt.Errorf("required mount role %q is omitted", role)
		}
		if !present {
			continue
		}
		if !defaultPresent {
			return Resolution{}, &UnavailableRoleError{Role: role}
		}
		if !sameManagedMount(defaultMount, mount) {
			return Resolution{}, fmt.Errorf("mount role %q differs from the host-specific default", role)
		}
	}
	if err := validateProjectRoles(project, configRoles); err != nil {
		return Resolution{}, err
	}
	worktreeRegistry, err := validateWorktreeTopology(project)
	if err != nil {
		return Resolution{}, err
	}

	logical := make([]logicalMount, 0, len(config.Common.Mounts)+2)
	for _, mount := range config.Common.Mounts {
		if mount.Role == projectenv.RoleHostMCPChannel {
			continue
		}
		if err := validateExistingMount(mount); err != nil {
			return Resolution{}, err
		}
		if err := validateConfiguredMountProtection(mount, worktreeRegistry); err != nil {
			return Resolution{}, err
		}
		logical = append(logical, logicalMount{
			mount: BindMount{Source: mount.Source, Target: mount.Target, ReadOnly: mount.ReadOnly},
			role:  mount.Role,
		})
	}
	logical = append(logical, logicalMount{mount: BindMount{
		Source: worktreeRegistry, Target: worktreeRegistry, ReadOnly: true,
	}})
	// The read-only child must follow its writable worktree parent; orderMountParentsFirst guarantees it below.
	launcherConfig := filepath.Join(project.WorktreeRoot, projectenv.Directory)
	logical = append(logical, logicalMount{mount: BindMount{
		Source: launcherConfig, Target: launcherConfig, ReadOnly: true,
	}})
	// The lease directory is the one host OMP uses, so OMP can write its session leases without any other part of
	// ~/.omp being mounted.
	ompLeaseDir := ""
	if ompState, present := configRoles[projectenv.RoleOMPState]; present {
		ompLeaseDir, err = hostOMPLeaseDir(ompState.Target)
		if err != nil {
			return Resolution{}, err
		}
		logical = append(logical, logicalMount{mount: BindMount{
			Source: ompLeaseDir,
			Target: filepath.Join(filepath.Dir(ompState.Target), "run", "session-owners"),
		}})
	}
	ompPluginsDir := configRoles[projectenv.RoleOMPPlugins].Source
	if project.Linked {
		logical = append(logical, logicalMount{mount: BindMount{
			Source: project.GitDir, Target: project.GitDir,
		}})
	}
	physical, provenance, err := normalizeLogicalMounts(logical)
	if err != nil {
		return Resolution{}, err
	}
	caches, err := resolveDependencyCaches(config.Common.DependencyCaches, hostHome, logical, worktreeRegistry)
	if err != nil {
		return Resolution{}, err
	}
	for _, cache := range caches {
		physical = append(physical, BindMount{Source: cache.Source, Target: cache.Target})
		provenance = append(provenance, MountProvenance{Mount: BindMount{Source: cache.Source, Target: cache.Target}, Roles: []projectenv.MountRole{}})
	}
	tmpfsMounts, err := resolveTmpfsMounts(
		project.WorktreeRoot,
		config.Common.TmpfsMounts,
		config.Common.UseHostPythonVenv,
		worktreeRegistry,
	)
	if err != nil {
		return Resolution{}, err
	}

	dockerStorage, err := resolveDockerStorage(project, config.Common.DockerStorage, os.Getuid())
	if err != nil {
		return Resolution{}, err
	}
	_, hostMCPChannel := configRoles[projectenv.RoleHostMCPChannel]
	degradations := make([]Degradation, 0, len(degradableRoleOrder))
	for _, role := range degradableRoleOrder {
		if _, defaultPresent := defaultRoles[role]; !defaultPresent {
			continue
		}
		if _, present := configRoles[role]; !present {
			degradations = append(degradations, Degradation{Role: role})
		}
	}
	return Resolution{
		Plan: Plan{
			DockerStorage:       dockerStorage,
			ProjectRoot:         project.WorktreeRoot,
			SessionNamePrefix:   sessionNamePrefix(project),
			WorkingDir:          project.RequestedDir,
			Mounts:              physical,
			Provenance:          provenance,
			HostMCPChannel:      hostMCPChannel,
			DependencyCaches:    caches,
			TmpfsMounts:         tmpfsMounts,
			WorktreeRegistryDir: worktreeRegistry,
			LauncherConfigDir:   launcherConfig,
			OMPLeaseDir:         ompLeaseDir,
			OMPPluginsDir:       ompPluginsDir,
		},
		Degradations: degradations,
	}, nil
}

func resolveTmpfsMounts(
	projectRoot string,
	configured []projectenv.TmpfsMountConfig,
	useHostPythonVenv bool,
	worktreeRegistry string,
) ([]TmpfsMount, error) {
	for _, mount := range configured {
		if !pathContains(projectRoot, mount.Target) || mount.Target == projectRoot {
			return nil, fmt.Errorf("tmpfs target %q must be inside working-tree root %q", mount.Target, projectRoot)
		}
	}
	if useHostPythonVenv {
		return nil, nil
	}

	result := make([]TmpfsMount, 0, len(configured)+1)
	seen := make(map[string]int, len(configured)+1)
	for _, mount := range configured {
		result = append(result, TmpfsMount{Target: mount.Target, Mode: mount.Mode})
		seen[mount.Target] = len(result) - 1
	}
	reservation, found, err := rootPythonVenvReservation(projectRoot)
	if err != nil {
		return nil, err
	}
	if found {
		if index, exists := seen[reservation.Target]; exists {
			result[index].CreateTarget = reservation.CreateTarget
			result[index].Owned = reservation.Owned
		} else {
			result = append(result, reservation)
			seen[reservation.Target] = len(result) - 1
		}
	}
	discovered, err := DiscoverPythonVirtualEnvironments(projectRoot)
	if err != nil {
		return nil, err
	}
	for _, target := range discovered {
		if index, found := seen[target]; found {
			// A discovered environment is a venv the user owns even when it was also listed as a
			// generic tmpfs mount, so upgrade the existing entry rather than leaving it root-owned.
			result[index].Owned = true
			continue
		}
		result = append(result, TmpfsMount{Target: target, Mode: projectenv.DefaultTmpfsMode, Owned: true})
		seen[target] = len(result) - 1
	}
	for first := range result {
		if PathsOverlap(result[first].Target, worktreeRegistry) {
			return nil, fmt.Errorf(
				"tmpfs target %q overlaps protected worktree registry %q",
				result[first].Target,
				worktreeRegistry,
			)
		}
		if strings.Contains(result[first].Target, ":") {
			return nil, fmt.Errorf("tmpfs target %q cannot be represented safely with Docker --tmpfs", result[first].Target)
		}
		for second := first + 1; second < len(result); second++ {
			if PathsOverlap(result[first].Target, result[second].Target) {
				return nil, fmt.Errorf(
					"tmpfs target %q overlaps tmpfs target %q",
					result[first].Target,
					result[second].Target,
				)
			}
		}
	}
	return result, nil
}

func resolveDependencyCaches(
	configured []projectenv.DependencyCacheConfig,
	hostHome string,
	logical []logicalMount,
	worktreeRegistry string,
) ([]DependencyCache, error) {
	if len(configured) == 0 {
		return nil, nil
	}
	if hostHome == "" {
		return nil, fmt.Errorf("host home is required when dependency caches are configured")
	}
	if err := ValidateMountPath("host home", hostHome); err != nil {
		return nil, err
	}
	result := make([]DependencyCache, 0, len(configured))
	for _, kind := range projectenv.DependencyCacheKindOrder {
		for _, cache := range configured {
			if cache.Kind != kind {
				continue
			}
			physical, err := validateDependencyCache(cache, hostHome, logical, result, worktreeRegistry)
			if err != nil {
				return nil, err
			}
			result = append(result, DependencyCache{Kind: cache.Kind, Source: physical, Target: cache.Source})
		}
	}
	return result, nil
}

func validateDependencyCache(
	cache projectenv.DependencyCacheConfig,
	hostHome string,
	logical []logicalMount,
	resolved []DependencyCache,
	worktreeRegistry string,
) (string, error) {
	if err := ValidateMountPath("dependency cache source", cache.Source); err != nil {
		return "", err
	}
	if cache.Source == string(filepath.Separator) || pathContains(cache.Source, hostHome) {
		return "", fmt.Errorf("dependency cache %q cannot be the host home or its ancestor", cache.Source)
	}
	physical, err := filepath.EvalSymlinks(cache.Source)
	if err != nil {
		return "", fmt.Errorf("resolve dependency cache %q: %w", cache.Source, err)
	}
	info, err := os.Stat(physical)
	if err != nil {
		return "", fmt.Errorf("inspect dependency cache %q: %w", cache.Source, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("dependency cache %q is not a directory", cache.Source)
	}
	if err := checkEffectiveAccess(physical); err != nil {
		return "", fmt.Errorf("dependency cache %q must be readable, writable, and searchable: %w", cache.Source, err)
	}
	if pathContains(physical, hostHome) {
		return "", fmt.Errorf("dependency cache %q resolves to the host home or its ancestor", cache.Source)
	}
	if PathsOverlap(cache.Source, worktreeRegistry) || PathsOverlap(physical, worktreeRegistry) {
		return "", fmt.Errorf(
			"dependency cache %q overlaps protected worktree registry %q",
			cache.Source,
			worktreeRegistry,
		)
	}
	for _, mount := range logical {
		// Launcher-derived mounts carry no role and cannot be canonicalized here; the registry check
		// above already covers them, because both of them are the registry or nested inside it.
		if mount.role == "" || mount.role == projectenv.RoleHostMCPChannel {
			continue
		}
		mountPhysical, evalErr := physicalMountSource(mount.role, mount.mount.Source)
		if evalErr != nil {
			return "", fmt.Errorf("resolve mount source %q while checking dependency cache: %w", mount.mount.Source, evalErr)
		}
		if PathsOverlap(cache.Source, mount.mount.Target) || PathsOverlap(physical, mountPhysical) {
			return "", fmt.Errorf("dependency cache %q overlaps mount %q", cache.Source, mount.mount.Source)
		}
	}
	for _, existing := range resolved {
		if PathsOverlap(cache.Source, existing.Target) || PathsOverlap(physical, existing.Source) {
			return "", fmt.Errorf("dependency cache %q overlaps dependency cache %q", cache.Source, existing.Target)
		}
	}
	return physical, nil
}

func managedRoleMap(
	mounts []projectenv.MountConfig,
	source string,
) (map[projectenv.MountRole]projectenv.MountConfig, error) {
	roles := make(map[projectenv.MountRole]projectenv.MountConfig, len(managedRolePolicies))
	for _, mount := range mounts {
		if _, managed := managedRolePolicies[mount.Role]; !managed {
			continue
		}
		if _, exists := roles[mount.Role]; exists {
			return nil, fmt.Errorf("%s configuration repeats mount role %q", source, mount.Role)
		}
		roles[mount.Role] = mount
	}
	return roles, nil
}

func sameManagedMount(first, second projectenv.MountConfig) bool {
	return first.Role == second.Role && first.Source == second.Source && first.Target == second.Target &&
		first.ReadOnly == second.ReadOnly
}

func validateProjectRoles(project gitproject.Project, roles map[projectenv.MountRole]projectenv.MountConfig) error {
	expected := map[projectenv.MountRole]BindMount{
		projectenv.RoleWorktree: {
			Source: project.WorktreeRoot,
			Target: project.WorktreeRoot,
		},
		projectenv.RolePrimaryCheckout: {
			Source:   project.PrimaryRoot,
			Target:   project.PrimaryRoot,
			ReadOnly: project.Linked,
		},
		projectenv.RoleCommonGitDir: {
			Source: project.CommonGitDir,
			Target: project.CommonGitDir,
		},
	}
	for role, want := range expected {
		mount, found := roles[role]
		if !found {
			return fmt.Errorf("required mount role %q is omitted", role)
		}
		if mount.Source != want.Source || mount.Target != want.Target || mount.ReadOnly != want.ReadOnly {
			return fmt.Errorf("required mount role %q does not match the discovered Git topology", role)
		}
	}
	return nil
}

func validateWorktreeTopology(project gitproject.Project) (string, error) {
	registry := filepath.Join(project.CommonGitDir, "worktrees")
	if err := ValidateMountPath("worktree registry", registry); err != nil {
		return "", err
	}
	if !project.Linked {
		return registry, nil
	}
	if err := ValidateMountPath("linked-worktree Git directory", project.GitDir); err != nil {
		return "", err
	}
	canonicalGitDir, err := filepath.EvalSymlinks(project.GitDir)
	if err != nil {
		return "", fmt.Errorf("canonicalize linked-worktree Git directory %q: %w", project.GitDir, err)
	}
	if canonicalGitDir != project.GitDir || filepath.Dir(project.GitDir) != registry {
		return "", fmt.Errorf(
			"unsupported linked-worktree Git directory %q: expected a canonical direct child of %q",
			project.GitDir,
			registry,
		)
	}
	return registry, nil
}

func validateConfiguredMountProtection(mount projectenv.MountConfig, worktreeRegistry string) error {
	switch mount.Role {
	// These three overlap the registry by Git topology alone, and validateProjectRoles has already
	// pinned each of them to the discovered path, so they cannot be aimed at the registry from
	// configuration. Every other mount is denied any overlap, ancestors included.
	case projectenv.RolePrimaryCheckout, projectenv.RoleCommonGitDir, projectenv.RoleWorktree:
		return nil
	}
	physicalSource, err := physicalMountSource(mount.Role, mount.Source)
	if err != nil {
		return fmt.Errorf("resolve mount source %q while protecting worktree metadata: %w", mount.Source, err)
	}
	if PathsOverlap(physicalSource, worktreeRegistry) || PathsOverlap(mount.Target, worktreeRegistry) {
		return fmt.Errorf(
			"mount source %q or target %q overlaps protected worktree registry %q",
			mount.Source,
			mount.Target,
			worktreeRegistry,
		)
	}
	return nil
}

type logicalMount struct {
	mount BindMount
	// role is empty exactly for launcher-derived mounts. That is load-bearing beyond provenance:
	// a derived source may not exist on the host yet at resolution time, so callers that canonicalize
	// sources must skip these entries and cover them by a path check against the derived path itself.
	// A role whose policy is createdOnLaunch may also lack its source; physicalMountSource covers it.
	role projectenv.MountRole
}

func validateExistingMount(mount projectenv.MountConfig) error {
	if err := ValidateMountPath("mount source", mount.Source); err != nil {
		return err
	}
	if mount.Source == string(filepath.Separator) {
		return fmt.Errorf("mount source %q cannot be the filesystem root", mount.Source)
	}
	if err := ValidateMountPath("mount target", mount.Target); err != nil {
		return err
	}
	info, err := os.Stat(mount.Source)
	if err != nil {
		if sourceCreatedOnLaunch(mount.Role, err) {
			return nil
		}
		return fmt.Errorf("inspect mount source %q: %w", mount.Source, err)
	}
	if mount.Role == projectenv.RoleHostGitConfig || mount.Role == projectenv.RoleClaudeConfig {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("mount role %q source %q is not a regular file", mount.Role, mount.Source)
		}
		return nil
	}
	if !info.IsDir() {
		return fmt.Errorf("mount source %q is not a directory", mount.Source)
	}
	return nil
}

func normalizeLogicalMounts(logical []logicalMount) ([]BindMount, []MountProvenance, error) {
	byMount := make(map[BindMount]int, len(logical))
	merged := make([]MountProvenance, 0, len(logical))
	for _, item := range logical {
		if index, found := byMount[item.mount]; found {
			if item.role != "" {
				merged[index].Roles = append(merged[index].Roles, item.role)
			}
			continue
		}
		for _, existing := range merged {
			if existing.Mount.Target == item.mount.Target {
				return nil, nil, fmt.Errorf("conflicting mounts for target %q", item.mount.Target)
			}
		}
		byMount[item.mount] = len(merged)
		roles := []projectenv.MountRole(nil)
		if item.role != "" {
			roles = append(roles, item.role)
		}
		merged = append(merged, MountProvenance{Mount: item.mount, Roles: roles})
	}

	merged = orderMountParentsFirst(merged)
	retained := make([]MountProvenance, 0, len(merged))
	for _, candidate := range merged {
		// Every retained container of one candidate is nested in the previous one, and
		// orderMountParentsFirst already placed parents before children, so the last match in this
		// forward scan is the nearest effective ancestor. Only that one may absorb the candidate:
		// absorbing into a farther ancestor would discard a mount that deliberately punches a
		// different access mode through an intervening one.
		nearestAncestor := -1
		for index := range retained {
			existing := &retained[index]
			if mountContains(existing.Mount, candidate.Mount) {
				nearestAncestor = index
				continue
			}
			if PathsOverlap(existing.Mount.Source, candidate.Mount.Source) ||
				PathsOverlap(existing.Mount.Target, candidate.Mount.Target) {
				return nil, nil, fmt.Errorf("unsafe overlapping mounts %+v and %+v", existing.Mount, candidate.Mount)
			}
		}
		if nearestAncestor >= 0 && retained[nearestAncestor].Mount.ReadOnly == candidate.Mount.ReadOnly {
			retained[nearestAncestor].Roles = append(retained[nearestAncestor].Roles, candidate.Roles...)
			continue
		}
		retained = append(retained, candidate)
	}
	mounts := make([]BindMount, 0, len(retained))
	for _, mount := range retained {
		mounts = append(mounts, mount.Mount)
	}
	return mounts, retained, nil
}

// orderMountParentsFirst is a stable topological ordering of the mount-containment relation.
// It chooses the first available input entry while ensuring every parent precedes each nested child.
func orderMountParentsFirst(mounts []MountProvenance) []MountProvenance {
	ordered := make([]MountProvenance, 0, len(mounts))
	placed := make([]bool, len(mounts))
	for len(ordered) < len(mounts) {
		for candidate := range mounts {
			if placed[candidate] {
				continue
			}
			hasUnplacedParent := false
			for parent := range mounts {
				if parent == candidate || placed[parent] {
					continue
				}
				if mountContains(mounts[parent].Mount, mounts[candidate].Mount) {
					hasUnplacedParent = true
					break
				}
			}
			if hasUnplacedParent {
				continue
			}
			ordered = append(ordered, mounts[candidate])
			placed[candidate] = true
		}
	}
	return ordered
}

func mountContains(parent, child BindMount) bool {
	sourceRelative, err := filepath.Rel(parent.Source, child.Source)
	if err != nil || sourceRelative == ".." || strings.HasPrefix(sourceRelative, ".."+string(filepath.Separator)) {
		return false
	}
	targetRelative, err := filepath.Rel(parent.Target, child.Target)
	if err != nil || targetRelative == ".." || strings.HasPrefix(targetRelative, ".."+string(filepath.Separator)) {
		return false
	}
	return sourceRelative == targetRelative
}

// PathsOverlap reports whether either canonical absolute path contains the other or they are equal.
func PathsOverlap(first string, second string) bool {
	return pathContains(first, second) || pathContains(second, first)
}

func pathContains(parent string, child string) bool {
	relative, err := filepath.Rel(parent, child)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func validateWorkingDirectory(workingDir string, worktreeRoot string) error {
	if err := ValidateMountPath("working directory", workingDir); err != nil {
		return err
	}
	if err := ValidateMountPath("working-tree root", worktreeRoot); err != nil {
		return err
	}

	relative, err := filepath.Rel(worktreeRoot, workingDir)
	if err != nil {
		return fmt.Errorf("compare working directory to working-tree root: %w", err)
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("working directory %q is outside working-tree root %q", workingDir, worktreeRoot)
	}
	return nil
}

// ValidateMountPath verifies one canonical absolute host or container path used in a bind-mount contract.
func ValidateMountPath(label string, path string) error {
	if path == "" {
		return fmt.Errorf("%s is empty", label)
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%s %q is not absolute", label, path)
	}
	if filepath.Clean(path) != path {
		return fmt.Errorf("%s %q is not canonical", label, path)
	}
	if strings.ContainsAny(path, ",\x00\n\r") {
		return fmt.Errorf("%s %q cannot be represented safely with Docker --mount", label, path)
	}
	return nil
}

// sourceCreatedOnLaunch reports whether err says a source is absent that the launch itself creates for role.
func sourceCreatedOnLaunch(role projectenv.MountRole, err error) bool {
	return managedRolePolicies[role].createdOnLaunch && errors.Is(err, os.ErrNotExist)
}

// physicalMountSource canonicalizes a configured mount source. A source the launch creates is still absent here; its
// configured path is already canonical, so it stands for itself in overlap checks.
func physicalMountSource(role projectenv.MountRole, source string) (string, error) {
	physical, err := filepath.EvalSymlinks(source)
	if sourceCreatedOnLaunch(role, err) {
		return source, nil
	}
	return physical, err
}
