package launchcli

import (
	"bytes"
	"errors"
	"fmt"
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
	// Roles are the host default entries of the omitted roles, in canonical role order.
	Roles []projectenv.MountConfig
	// Ports is the OMP port proposal over the configuration with Roles added.
	Ports OMPPortProposal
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
// reveals arrive together. Like port discovery, detection never fails on the configuration itself: one that does
// not load or resolve offers no roles, and its ports proposal carries the skip reason.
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
	if err != nil {
		// Port discovery reports the same failure, against the ports this configuration forwards.
		ports, err := ProposeOMPHostPorts(input)
		return ConfigUpdate{Ports: ports}, err
	}
	update := ConfigUpdate{Roles: missingRoles(defaults, resolution.Degradations)}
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

// ApplyConfigUpdate adds update to config.toml without changing its existing text: role blocks are appended, and
// ports go into the file's [host_ports] table or, when it has none, a complete section is appended. The result must
// load and resolve to a plan that carries every added role and port before it is written; otherwise nothing is
// written and the error lists the blocks to add by hand. An empty update writes nothing but still fails on a
// configuration that does not load or resolve, so "up to date" is never said of a file a launch rejects.
func ApplyConfigUpdate(project gitproject.Project, host launcher.HostEnvironment, update ConfigUpdate) error {
	root := project.WorktreeRoot
	content, mode, err := projectenv.ReadLocalConfig(root)
	if err != nil {
		return err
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
	if err := validateUpdate(project, host, updated, update); err != nil {
		return refuse(err)
	}
	if update.Empty() {
		return nil
	}
	return projectenv.WriteLocalConfig(root, updated, mode)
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

// validateUpdate loads the updated content with common.toml over the host defaults and resolves it as a launch
// would, then checks that every added role and port survived.
func validateUpdate(
	project gitproject.Project,
	host launcher.HostEnvironment,
	content []byte,
	update ConfigUpdate,
) error {
	defaults, err := launcher.DefaultProjectConfig(project, host, updateDefaultsImage)
	if err != nil {
		return err
	}
	config, _, err := projectenv.LoadLayersWithLocal(project.WorktreeRoot, defaults, content)
	if err != nil {
		return err
	}
	resolution, err := launchplan.ResolveWithHostHome(project, defaults, config, host.HomeDir)
	if err != nil {
		return launcher.WithOMPStateCause(err, host)
	}
	for _, mount := range update.Roles {
		if slices.Contains(resolution.Degradations, launchplan.Degradation{Role: mount.Role}) {
			return fmt.Errorf("mount role %q is still omitted after the update", mount.Role)
		}
	}
	for _, port := range update.Ports.Added {
		if got, found := config.HostPorts[port.Name]; !found || got != port.Port {
			return fmt.Errorf("host port %s = %d is not in the updated [host_ports]", port.Name, port.Port)
		}
	}
	return nil
}

// refusal names why config.toml was not changed and, when the update adds anything, the blocks to add by hand.
func refusal(cause error, update ConfigUpdate, origin string) error {
	message := fmt.Sprintf("cannot update %s/%s: %v", projectenv.Directory, projectenv.ConfigName, cause)
	if update.Empty() {
		return errors.New(message)
	}
	var blocks bytes.Buffer
	if mounts, err := projectenv.AppendMounts(nil, update.Roles); err == nil {
		blocks.Write(mounts)
	}
	if len(update.Ports.Added) != 0 {
		if blocks.Len() != 0 {
			blocks.WriteByte('\n')
		}
		if origin == projectenv.ConfigName {
			blocks.WriteString("# entries for the existing [host_ports] table\n" +
				strings.Join(update.PortEntries(), "\n") + "\n")
		} else if err := projectenv.EncodeHostPorts(update.Ports.Section, &blocks); err != nil {
			return errors.New(message)
		}
	}
	return fmt.Errorf("%s\nAdd these blocks to %s/%s by hand:\n\n%s", message, projectenv.Directory,
		projectenv.ConfigName, strings.TrimSuffix(blocks.String(), "\n"))
}
