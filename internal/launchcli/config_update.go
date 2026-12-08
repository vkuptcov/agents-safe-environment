package launchcli

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/vkuptcov/agents-safe-environment/internal/gitproject"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/launchplan"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

// updateDefaultsImage fills the image the host defaults require. An update reads and writes only mount roles and
// host ports, so the value never reaches config.toml or a launch.
const updateDefaultsImage = "agents-safe-mvp:local"

// ConfigUpdate is what an existing config.toml lacks that this host offers: optional mount roles of the host default
// and OMP host ports.
type ConfigUpdate struct {
	// Roles are the host default entries of the omitted roles whose addition a launch accepts, in canonical role
	// order.
	Roles []projectenv.MountConfig
	// Ports is the OMP port proposal over the configuration with Roles added.
	Ports OMPPortProposal
	// Dropped are the omitted roles that are not offered because a launch would reject the configuration with them.
	Dropped []DroppedRole
}

// DroppedRole is an omitted role the update does not offer, and why.
type DroppedRole struct {
	Role projectenv.MountRole
	// Cause is the launch failure the role's addition causes, with paths below the home directory in the ~/ form.
	Cause string
}

// Empty reports that there is nothing to add.
func (update ConfigUpdate) Empty() bool {
	return len(update.Roles) == 0 && len(update.Ports.Added) == 0
}

// RoleNames lists the roles to add, for output.
func (update ConfigUpdate) RoleNames() []string {
	names := make([]string, 0, len(update.Roles))
	for _, mount := range update.Roles {
		names = append(names, string(mount.Role))
	}
	return names
}

// PortEntries lists the ports to add as "name = port", for output.
func (update ConfigUpdate) PortEntries() []string {
	entries := make([]string, 0, len(update.Ports.Added))
	for _, port := range update.Ports.Added {
		entries = append(entries, port.Name+" = "+strconv.Itoa(port.Port))
	}
	return entries
}

// DetectConfigUpdate finds what this worktree's configuration lacks: the optional roles a launch reports as omitted,
// and the OMP host ports proposed over the configuration with those roles added, so omp_state and the ports it
// reveals arrive together. A role is offered only when a launch accepts the configuration with it added; the others
// are listed in Dropped. Like port discovery, detection never fails on the configuration itself: one that a launch
// rejects offers no roles, and its ports proposal carries the skip reason.
func DetectConfigUpdate(
	project gitproject.Project,
	host launcher.HostEnvironment,
	lookupEnv func(string) (string, bool),
) (ConfigUpdate, error) {
	skipped := func(err error) (ConfigUpdate, error) {
		ports := SkippedOMPPorts(err.Error(), host.HomeDir, host.OMPAgentDir, project.WorktreeRoot, nil)
		return ConfigUpdate{Ports: ports}, nil
	}
	defaults, err := launcher.DefaultProjectConfig(project, host, updateDefaultsImage)
	if err != nil {
		return skipped(err)
	}
	config, _, err := projectenv.LoadLayers(project.WorktreeRoot, defaults)
	if err != nil {
		return skipped(err)
	}
	input := OMPPortInput{Project: project, Host: host, Defaults: defaults, Config: config, LookupEnv: lookupEnv}
	resolution, err := launchplan.ResolveWithHostHome(project, defaults, config, host.HomeDir)
	if err == nil {
		err = launcher.CheckHostMCP(resolution.Plan, host.HomeDir, config, lookupEnv)
	}
	if err != nil {
		// Port discovery reports the same failure, against the ports this configuration forwards.
		ports, err := ProposeOMPHostPorts(input)
		return ConfigUpdate{Ports: ports}, err
	}
	update := ConfigUpdate{}
	check := launchCheck{project: project, host: host, defaults: defaults, lookupEnv: lookupEnv}
	update.Roles, update.Dropped = addableRoles(check, config, missingRoles(defaults, resolution.Degradations))
	input.Config.Common.Mounts = append(slices.Clone(config.Common.Mounts), update.Roles...)
	update.Ports, err = ProposeOMPHostPorts(input)
	if err != nil {
		return ConfigUpdate{}, err
	}
	return update, nil
}

// missingRoles maps the omitted roles to their host default entries, keeping the degradation order.
func missingRoles(defaults projectenv.ProjectConfig, degradations []launchplan.Degradation) []projectenv.MountConfig {
	var roles []projectenv.MountConfig
	for _, degradation := range degradations {
		index := slices.IndexFunc(defaults.Common.Mounts, func(mount projectenv.MountConfig) bool {
			return mount.Role == degradation.Role
		})
		if index >= 0 {
			roles = append(roles, defaults.Common.Mounts[index])
		}
	}
	return roles
}

// addableRoles keeps the omitted roles whose addition a launch accepts. The usual case, all of them together, costs
// one check. Otherwise each role is tried in canonical order on top of the ones already kept, so the kept set as a
// whole is accepted too, and each rejected role is returned with its cause.
func addableRoles(
	check launchCheck,
	config projectenv.ProjectConfig,
	missing []projectenv.MountConfig,
) (roles []projectenv.MountConfig, dropped []DroppedRole) {
	if len(missing) == 0 || check.accepts(withRoles(config, missing)) == nil {
		return missing, nil
	}
	for _, mount := range missing {
		if err := check.accepts(withRoles(config, append(slices.Clone(roles), mount))); err != nil {
			cause := homeRelative(err.Error(), check.host.HomeDir)
			dropped = append(dropped, DroppedRole{Role: mount.Role, Cause: cause})
			continue
		}
		roles = append(roles, mount)
	}
	return roles, dropped
}

// withRoles returns config with roles appended to its mounts, leaving config itself unchanged.
func withRoles(config projectenv.ProjectConfig, roles []projectenv.MountConfig) projectenv.ProjectConfig {
	config.Common.Mounts = append(slices.Clone(config.Common.Mounts), roles...)
	return config
}

// launchCheck is a cold launch of this worktree from the invoking terminal, whose environment decides whether a
// host MCP channel can be made.
type launchCheck struct {
	project   gitproject.Project
	host      launcher.HostEnvironment
	defaults  projectenv.ProjectConfig
	lookupEnv func(string) (string, bool)
}

// accepts returns nil when the launch accepts config: it resolves to a launch plan and passes the read-only host
// forwarding preflight of a new session.
func (check launchCheck) accepts(config projectenv.ProjectConfig) error {
	resolution, err := launchplan.ResolveWithHostHome(check.project, check.defaults, config, check.host.HomeDir)
	if err != nil {
		return launcher.WithOMPStateCause(err, check.host)
	}
	return launcher.CheckHostMCP(resolution.Plan, check.host.HomeDir, config, check.lookupEnv)
}

// ApplyConfigUpdate adds update to config.toml without changing its existing text: role blocks are appended, and
// ports go into the file's [host_ports] table or, when it has none, a complete section is appended. Two checks run
// before anything is written. The configuration with the update merged in memory must pass the checks a launch
// applies; when it does not, the error is the cause alone, because adding the blocks by hand would fail the same way.
// The edited text must then load to that configuration; when it does not, the text cannot be extended and the error
// lists the blocks to add by hand. An empty update writes nothing but still fails on a configuration a launch
// rejects, so "up to date" is never said of such a file.
func ApplyConfigUpdate(
	project gitproject.Project,
	host launcher.HostEnvironment,
	lookupEnv func(string) (string, bool),
	update ConfigUpdate,
) error {
	root := project.WorktreeRoot
	content, mode, err := projectenv.ReadLocalConfig(root)
	if err != nil {
		return err
	}
	defaults, err := launcher.DefaultProjectConfig(project, host, updateDefaultsImage)
	if err != nil {
		return cannotUpdate(err)
	}
	config, _, err := projectenv.LoadLayersWithLocal(root, defaults, content)
	if err != nil {
		return cannotUpdate(err)
	}
	merged := withRoles(config, update.Roles)
	if len(update.Ports.Added) != 0 {
		merged.HostPorts = maps.Clone(update.Ports.Section)
	}
	check := launchCheck{project: project, host: host, defaults: defaults, lookupEnv: lookupEnv}
	if err := check.accepts(merged); err != nil {
		return cannotUpdate(err)
	}
	if update.Empty() {
		return nil
	}
	origin := ""
	if len(update.Ports.Added) != 0 {
		if origin, err = projectenv.HostPortsOrigin(root); err != nil {
			return err
		}
	}
	refuse := func(cause error) error {
		return refusal(cause, update, origin)
	}
	updated, err := projectenv.AppendMounts(content, update.Roles)
	if err != nil {
		return refuse(err)
	}
	if updated, err = appendPorts(updated, update.Ports, origin); err != nil {
		return refuse(err)
	}
	if err := validateUpdate(check, updated, update); err != nil {
		return refuse(err)
	}
	return projectenv.WriteLocalConfig(root, updated, mode)
}

// cannotUpdate names why config.toml was not changed.
func cannotUpdate(cause error) error {
	return fmt.Errorf("cannot update %s/%s: %w", projectenv.Directory, projectenv.ConfigName, cause)
}

// appendPorts adds the proposed ports: into config.toml's own [host_ports] table when it has one, else as the
// complete proposed section, which replaces the common.toml section or the built-in port.
func appendPorts(content []byte, ports OMPPortProposal, origin string) ([]byte, error) {
	if len(ports.Added) == 0 {
		return content, nil
	}
	if origin != projectenv.ConfigName {
		return projectenv.AppendHostPortsSection(content, ports.Section)
	}
	added := make([]projectenv.HostPort, 0, len(ports.Added))
	for _, port := range ports.Added {
		added = append(added, projectenv.HostPort{Name: port.Name, Port: port.Port})
	}
	return projectenv.InsertHostPorts(content, added)
}

// validateUpdate loads the edited content with common.toml over the host defaults and checks it as a launch would,
// then that every added port landed in [host_ports]. An appended [[common.mounts]] block cannot land anywhere else,
// but an inserted port line could, if a multi-line string held a line that looks like the header.
func validateUpdate(check launchCheck, content []byte, update ConfigUpdate) error {
	config, _, err := projectenv.LoadLayersWithLocal(check.project.WorktreeRoot, check.defaults, content)
	if err != nil {
		return err
	}
	if err := check.accepts(config); err != nil {
		return err
	}
	for _, port := range update.Ports.Added {
		if got, found := config.HostPorts[port.Name]; !found || got != port.Port {
			return fmt.Errorf("host port %s = %d is not in the updated [host_ports]", port.Name, port.Port)
		}
	}
	return nil
}

// refusal names why the text of config.toml could not be extended and the blocks to add by hand. Port entries for
// a host_ports value config.toml defines without a header line must be written in that value's own form.
func refusal(cause error, update ConfigUpdate, origin string) error {
	message := cannotUpdate(cause).Error()
	var blocks bytes.Buffer
	if mounts, err := projectenv.AppendMounts(nil, update.Roles); err == nil {
		blocks.Write(mounts)
	}
	if len(update.Ports.Added) != 0 {
		if blocks.Len() != 0 {
			blocks.WriteByte('\n')
		}
		if origin == projectenv.ConfigName {
			note := "# entries for the existing [host_ports] table\n"
			if errors.Is(cause, projectenv.ErrNoHostPortsHeader) {
				note = "# add these entries to the existing host_ports value\n"
			}
			blocks.WriteString(note + strings.Join(update.PortEntries(), "\n") + "\n")
		} else if err := projectenv.EncodeHostPorts(update.Ports.Section, &blocks); err != nil {
			return errors.New(message)
		}
	}
	return fmt.Errorf("%s\nAdd these blocks to %s/%s by hand:\n\n%s", message, projectenv.Directory,
		projectenv.ConfigName, strings.TrimSuffix(blocks.String(), "\n"))
}
