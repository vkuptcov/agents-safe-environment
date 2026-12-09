// Package launchcli composes host and project resolution into the launch-facing configuration the
// public binaries hand to cli.Run. It sits above both launcher and cli so neither leaf package has to
// depend on the other, and it is the single adapter all launchers share so they cannot silently drift
// when the resolved configuration shape changes.
package launchcli

import (
	"context"
	"os"

	"github.com/vkuptcov/agents-safe-environment/internal/cli"
	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// Dependencies returns the production operations a launcher binary hands to cli.Run.
func Dependencies() cli.Dependencies {
	return DependenciesWithGaps(nil)
}

// ProductGaps returns a product's own configuration gaps of a resolved launch, things `agents-safe init --update`
// can add. It receives the full host and resolution, which the view cli.Run consumes does not carry: the update
// extends the configuration before the invocation's overrides, so a gap is judged on that one.
type ProductGaps func(
	project gitproject.Project,
	host launcher.HostEnvironment,
	resolved launcher.ResolvedProjectConfig,
) []string

// DependenciesWithGaps is Dependencies for a product whose launch reports its own configuration gaps; nil gaps
// reports none.
func DependenciesWithGaps(gaps ProductGaps) cli.Dependencies {
	return cli.Dependencies{
		Discover: gitproject.Discover,
		ResolveConfig: func(
			project gitproject.Project, defaultImage string, overrides launchplan.Overrides,
		) (cli.ResolvedConfig, error) {
			return resolveConfig(project, defaultImage, overrides, gaps)
		},
		NewLauncher: func(hostHome string) (cli.Launcher, error) {
			return launcher.NewDockerLauncher(hostHome)
		},
	}
}

// ResolveConfig resolves the host environment and project configuration for one discovered project and
// flattens the result into the view cli.Run consumes.
func ResolveConfig(
	project gitproject.Project,
	defaultImage string,
	overrides launchplan.Overrides,
) (cli.ResolvedConfig, error) {
	return resolveConfig(project, defaultImage, overrides, nil)
}

// resolveConfig is ResolveConfig with the product's gaps, when gaps is set, in the view's Gaps.
func resolveConfig(
	project gitproject.Project,
	defaultImage string,
	overrides launchplan.Overrides,
	gaps ProductGaps,
) (cli.ResolvedConfig, error) {
	host, err := launcher.ResolveHostEnvironment()
	if err != nil {
		return cli.ResolvedConfig{}, err
	}
	// A config-less launch generates the default in memory; warnings from that discovery (for example a uv
	// config override skipped for safety) are captured here and surfaced before launch. Routine "cache
	// unavailable" diagnostics are intentionally not shown at launch — they are init-time noise.
	var warnings []string
	resolved, err := launcher.ResolveProjectConfig(project, host, defaultImage, overrides,
		func(project gitproject.Project, host launcher.HostEnvironment) (projectenv.ProjectConfig, error) {
			config, resolution, err := GenerateDefaultConfig(
				context.Background(), project, host, defaultImage, autoHostCacheSelection())
			if err != nil {
				return projectenv.ProjectConfig{}, err
			}
			warnings = resolution.Warnings
			if overrides.NoHostPortsOverride && overrides.NoHostPorts {
				// --no-host-ports reads no product file, and the ports would not be forwarded.
				return config, nil
			}
			// The in-memory config is what agents-safe init would write, OMP host ports included, so a config-less
			// launch forwards them as it forwards product MCP endpoints.
			ports, err := ProposeGeneratedHostPorts(project, host, config, os.LookupEnv)
			if err != nil {
				return projectenv.ProjectConfig{}, err
			}
			if ports.Section != nil {
				config.HostPorts = ports.Section
			}
			return config, nil
		})
	if err != nil {
		return cli.ResolvedConfig{}, err
	}
	view := cli.ResolvedConfig{
		Plan:          resolved.Resolution.Plan,
		Image:         resolved.Config.Common.Image,
		Options:       resolved.Options,
		ProjectConfig: resolved.Config,
		Degradations:  resolved.Resolution.Degradations,
		Warnings:      append(warnings, resolved.Warnings...),
		DefaultRoles:  defaultRoles(resolved.Defaults),
		HostHome:      host.HomeDir,
	}
	if host.OMPStateUnavailable != "" {
		view.AbsentRoleCauses = map[projectenv.MountRole]string{projectenv.RoleOMPState: host.OMPStateUnavailable}
	}
	if gaps != nil {
		view.Gaps = gaps(project, host, resolved)
	}
	return view, nil
}

// defaultRoles lists the mount roles this host's default configuration provides.
func defaultRoles(defaults projectenv.ProjectConfig) []projectenv.MountRole {
	roles := make([]projectenv.MountRole, 0, len(defaults.Common.Mounts))
	for _, mount := range defaults.Common.Mounts {
		roles = append(roles, mount.Role)
	}
	return roles
}

// GenerateDefaultConfig builds the complete default project configuration for a project that has no
// persisted config.toml, seeded with the host dependency caches for selection. It is the single generator
// shared by `agents-safe init` (which encodes the result to config.toml) and a config-less launch (which
// keeps it in memory), so launching without config.toml resolves the same contract init would have
// written. The returned HostCacheResolution carries the non-fatal auto-discovery diagnostics. The cache
// probes impose their own timeouts, so context.Background() is sufficient and cannot hang a launch.
func GenerateDefaultConfig(
	ctx context.Context,
	project gitproject.Project,
	host launcher.HostEnvironment,
	image string,
	selection HostCacheSelection,
) (projectenv.ProjectConfig, HostCacheResolution, error) {
	config, err := launcher.DefaultProjectConfig(project, host, image)
	if err != nil {
		return projectenv.ProjectConfig{}, HostCacheResolution{}, err
	}
	resolution, err := ResolveHostCaches(ctx, selection, project, config, host.HomeDir)
	if err != nil {
		return projectenv.ProjectConfig{}, HostCacheResolution{}, err
	}
	config.Common.DependencyCaches = resolution.Caches
	return config, resolution, nil
}

// autoHostCacheSelection returns the init default cache selection: auto-discover Go and uv caches,
// dropping any that are unavailable. "auto" is a fixed literal that ParseHostCacheSelection never rejects.
func autoHostCacheSelection() HostCacheSelection {
	selection, _ := ParseHostCacheSelection("auto")
	return selection
}
