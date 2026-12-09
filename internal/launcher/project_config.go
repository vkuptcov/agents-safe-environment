package launcher

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// HostEnvironment is the Docker-free host state needed to serialize project defaults and build launch requests.
type HostEnvironment struct {
	HomeDir          string
	GitConfig        string
	CodexHome        string
	ClaudeConfigDir  string
	ClaudeConfigFile string
	ClineHome        string
	// OMPAgentDir is the canonical host ~/.omp/agent; empty when absent or when the host uses the XDG layout.
	OMPAgentDir string
	// OMPStateUnavailable names why OMPAgentDir is empty on an XDG host; it is empty otherwise.
	OMPStateUnavailable string
	// OMPPluginsDir is the host ~/.omp/plugins, which may not exist yet; empty on an XDG-layout host or a host without
	// OMP state.
	OMPPluginsDir  string
	PersonalSkills string
}

// ResolvedProjectConfig is the complete configuration and physical mount contract for one invocation.
type ResolvedProjectConfig struct {
	// Config is the layered configuration with the invocation's overrides applied: what this launch runs with.
	Config projectenv.ProjectConfig
	// Layered is the layered configuration before the invocation's overrides: what the configuration files (or the
	// config-less default) say, and what `agents-safe init --update` extends.
	Layered    projectenv.ProjectConfig
	Defaults   projectenv.ProjectConfig
	Resolution launchplan.Resolution
	Options    launchplan.Options
	// Warnings are operator-facing notices about the config layers, such as a config.toml value
	// shadowing a different common.toml value. They apply to every launch path.
	Warnings []string
}

// ConfiglessConfigGenerator produces the complete in-memory configuration for a project that carries no
// config.toml. It is the same generator `agents-safe init` uses to write the file, so a config-less launch
// (for example a linked worktree whose git-ignored config was never materialized) resolves the identical
// contract, including its auto-discovered dependency caches. A nil generator falls back to the plain host
// defaults with no caches.
type ConfiglessConfigGenerator func(
	project gitproject.Project,
	host HostEnvironment,
) (projectenv.ProjectConfig, error)

// ResolveProjectConfig applies the documented defaults -> common.toml -> config.toml -> explicit-flags order for
// one discovered project. The base follows exactly two paths: with a persisted config.toml it is the plain
// defaults, and without one it is the same default `agents-safe init` would have written, including discovered
// caches. Both config layers then overlay that base, and explicit CLI flags override the result.
func ResolveProjectConfig(
	project gitproject.Project,
	host HostEnvironment,
	defaultImage string,
	overrides launchplan.Overrides,
	generateConfigless ConfiglessConfigGenerator,
) (ResolvedProjectConfig, error) {
	defaults, err := DefaultProjectConfig(project, host, defaultImage)
	if err != nil {
		return ResolvedProjectConfig{}, err
	}
	configExists, err := projectenv.ConfigFileExists(project.WorktreeRoot)
	if err != nil {
		return ResolvedProjectConfig{}, err
	}
	base := defaults
	if !configExists && generateConfigless != nil {
		base, err = generateConfigless(project, host)
		if err != nil {
			return ResolvedProjectConfig{}, err
		}
	}
	config, warnings, err := projectenv.LoadLayers(project.WorktreeRoot, base)
	if err != nil {
		return ResolvedProjectConfig{}, err
	}
	layered := config
	if overrides.ImageOverride {
		config.Common.Image = overrides.Image
	}
	if overrides.NoHostPortsOverride {
		config.Common.NoHostPorts = overrides.NoHostPorts
	}
	if overrides.UseHostPythonVenvOverride {
		config.Common.UseHostPythonVenv = overrides.UseHostPythonVenv
	}
	if overrides.DockerStorageOverride {
		config.Common.DockerStorage = projectenv.DockerStorageMode(overrides.DockerStorage)
	}
	if overrides.KeepContainerOverride {
		config.Common.KeepContainer = overrides.KeepContainer
	}
	hostPorts, hostPortsBuiltin := projectenv.ResolveHostPorts(config)
	resolution, err := launchplan.ResolveWithHostHome(project, defaults, config, host.HomeDir)
	if err != nil {
		return ResolvedProjectConfig{}, WithOMPHostCause(err, host)
	}
	return ResolvedProjectConfig{
		Config:     config,
		Layered:    layered,
		Defaults:   defaults,
		Resolution: resolution,
		Options: launchplan.Options{
			ImageOverride:     overrides.ImageOverride,
			NoHostPorts:       config.Common.NoHostPorts,
			HostPorts:         hostPorts,
			HostPortsBuiltin:  hostPortsBuiltin,
			UseHostPythonVenv: config.Common.UseHostPythonVenv,
			KeepContainer:     config.Common.KeepContainer,
		},
		Warnings: warnings,
	}, nil
}

// WithOMPHostCause adds the host's reason to a resolution error for an explicit omp_state or omp_plugins role the
// host default lacks, so the developer learns why the role is unavailable rather than only that it is. Other errors
// are returned unchanged.
func WithOMPHostCause(err error, host HostEnvironment) error {
	var unavailable *launchplan.UnavailableRoleError
	if errors.As(err, &unavailable) && host.OMPStateUnavailable != "" &&
		(unavailable.Role == projectenv.RoleOMPState || unavailable.Role == projectenv.RoleOMPPlugins) {
		return fmt.Errorf("%w: %s", err, host.OMPStateUnavailable)
	}
	return err
}

// DefaultImage is the container image the launcher binaries use when neither --image nor configuration selects one.
const DefaultImage = "agents-safe-mvp:local"

// DefaultProjectConfig returns the full typed snapshot generated for one project and host environment.
func DefaultProjectConfig(
	project gitproject.Project,
	host HostEnvironment,
	image string,
) (projectenv.ProjectConfig, error) {
	if err := validateHostEnvironment(host); err != nil {
		return projectenv.ProjectConfig{}, err
	}
	if image == "" {
		return projectenv.ProjectConfig{}, fmt.Errorf("default image is empty")
	}

	mounts := make([]projectenv.MountConfig, 0, 10)
	if host.GitConfig != "" {
		mounts = append(mounts, projectenv.MountConfig{
			Role:     projectenv.RoleHostGitConfig,
			Source:   host.GitConfig,
			Target:   filepath.Join(host.HomeDir, ".gitconfig"),
			ReadOnly: true,
			Comment:  "Optional: expose host Git identity and includes read-only.",
		})
	}
	mounts = append(mounts,
		projectenv.MountConfig{
			Role:     projectenv.RolePrimaryCheckout,
			Source:   project.PrimaryRoot,
			Target:   project.PrimaryRoot,
			ReadOnly: project.Linked,
			Comment:  "Required: expose the primary checkout for Git topology.",
		},
		projectenv.MountConfig{
			Role:    projectenv.RoleCommonGitDir,
			Source:  project.CommonGitDir,
			Target:  project.CommonGitDir,
			Comment: "Required: keep shared Git metadata writable.",
		},
		projectenv.MountConfig{
			Role:    projectenv.RoleWorktree,
			Source:  project.WorktreeRoot,
			Target:  project.WorktreeRoot,
			Comment: "Required: expose the selected worktree writable.",
		},
	)
	if host.CodexHome != "" {
		mounts = append(mounts, projectenv.MountConfig{
			Role:    projectenv.RoleCodexHome,
			Source:  host.CodexHome,
			Target:  containerCodexHome(host.HomeDir),
			Comment: "Optional: persist host Codex state.",
		})
	}
	if host.ClaudeConfigDir != "" {
		mounts = append(mounts, projectenv.MountConfig{
			Role:    projectenv.RoleClaudeHome,
			Source:  host.ClaudeConfigDir,
			Target:  containerClaudeConfigDir(host.HomeDir),
			Comment: "Optional: persist host Claude Code state.",
		})
	}
	if host.ClaudeConfigFile != "" {
		mounts = append(mounts, projectenv.MountConfig{
			Role:    projectenv.RoleClaudeConfig,
			Source:  host.ClaudeConfigFile,
			Target:  filepath.Join(host.HomeDir, ".claude.json"),
			Comment: "Optional: persist host Claude Code global configuration.",
		})
	}
	if host.ClineHome != "" {
		mounts = append(mounts, projectenv.MountConfig{
			Role:    projectenv.RoleClineState,
			Source:  host.ClineHome,
			Target:  containerClineHome(host.HomeDir),
			Comment: "Optional: persist host Cline state.",
		})
	}
	if host.OMPAgentDir != "" {
		mounts = append(mounts, projectenv.MountConfig{
			Role:    projectenv.RoleOMPState,
			Source:  host.OMPAgentDir,
			Target:  containerOMPAgentDir(host.HomeDir),
			Comment: "Optional: persist host OMP agent state.",
		})
	}
	if host.OMPPluginsDir != "" {
		mounts = append(mounts, projectenv.MountConfig{
			Role:    projectenv.RoleOMPPlugins,
			Source:  host.OMPPluginsDir,
			Target:  containerOMPPluginsDir(host.HomeDir),
			Comment: "Optional: persist host OMP plugins.",
		})
	}
	if host.PersonalSkills != "" {
		mounts = append(mounts, projectenv.MountConfig{
			Role:     projectenv.RolePersonalSkills,
			Source:   host.PersonalSkills,
			Target:   filepath.Join(host.HomeDir, ".agents", "skills"),
			ReadOnly: true,
			Comment:  "Optional: expose personal skills read-only.",
		})
	}
	mounts = append(mounts, projectenv.MountConfig{
		Role:    projectenv.RoleHostMCPChannel,
		Source:  projectenv.HostMCPChannelSource,
		Target:  projectenv.HostMCPChannelTarget,
		Comment: "Optional: forward eligible host MCP endpoints.",
	})

	config := projectenv.ProjectConfig{
		Common: projectenv.CommonConfig{
			PortableCommonConfig: projectenv.PortableCommonConfig{DockerStorage: projectenv.DefaultDockerStorage, Image: image},
			HostCommonConfig:     projectenv.HostCommonConfig{Mounts: mounts},
		},
		Codex:  projectenv.ProductConfig{Arguments: append([]string(nil), codexDefaultSandboxArgs...)},
		Claude: projectenv.ProductConfig{Arguments: append([]string(nil), claudeDefaultPermissionArgs...)},
	}
	if err := projectenv.Validate(config); err != nil {
		return projectenv.ProjectConfig{}, fmt.Errorf("validate generated project configuration: %w", err)
	}
	return config, nil
}

func validateHostEnvironment(host HostEnvironment) error {
	if host.HomeDir == "" {
		return fmt.Errorf("host home directory is empty")
	}
	// The home directory is validated as a mount target: it names a container path, not a bind source, so the
	// filesystem-root check that ValidatePath applies to sources does not apply here.
	if err := projectenv.ValidatePath("host home directory", host.HomeDir, false); err != nil {
		return err
	}
	for _, value := range []struct {
		label string
		path  string
	}{
		{"host Git config", host.GitConfig},
		{"host Codex home", host.CodexHome},
		{"host Claude config directory", host.ClaudeConfigDir},
		{"host Claude global config", host.ClaudeConfigFile},
		{"host Cline state", host.ClineHome},
		{"host OMP agent state", host.OMPAgentDir},
		{"host OMP plugins", host.OMPPluginsDir},
		{"personal skills", host.PersonalSkills},
	} {
		if value.path == "" {
			continue
		}
		if err := projectenv.ValidatePath(value.label, value.path, true); err != nil {
			return err
		}
	}
	return nil
}
