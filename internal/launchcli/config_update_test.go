package launchcli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/ompconfig"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
	"github.com/vkuptcov/agents-safe-environment/internal/testutil/configtest"
)

// configUpdateFixture is a host with Cline and OMP state and a worktree whose config.toml a test writes.
type configUpdateFixture struct {
	*ompPortsFixture
	host     launcher.HostEnvironment
	defaults projectenv.ProjectConfig
}

func newConfigUpdateFixture(t *testing.T) *configUpdateFixture {
	t.Helper()
	ports := newOMPPortsFixture(t)
	host := ports.input.Host
	host.ClineHome = filepath.Join(ports.home, ".cline")
	if err := os.MkdirAll(host.ClineHome, 0o755); err != nil {
		t.Fatal(err)
	}
	defaults, err := launcher.DefaultProjectConfig(ports.input.Project, host, "test:image")
	if err != nil {
		t.Fatal(err)
	}
	return &configUpdateFixture{ompPortsFixture: ports, host: host, defaults: defaults}
}

// snapshot writes config.toml as init writes it for a host that lacked the omitted roles, followed by extra.
func (fixture *configUpdateFixture) snapshot(t *testing.T, extra string, omitted ...projectenv.MountRole) []byte {
	t.Helper()
	return configtest.WriteSnapshot(t, fixture.root, fixture.defaults, extra, omitted...)
}

func (fixture *configUpdateFixture) configPath() string {
	return filepath.Join(fixture.root, projectenv.Directory, projectenv.ConfigName)
}

func (fixture *configUpdateFixture) detect(t *testing.T) ConfigUpdate {
	t.Helper()
	update, err := DetectConfigUpdate(fixture.input.Project, fixture.host, fixture.input.LookupEnv)
	if err != nil {
		t.Fatalf("DetectConfigUpdate() error = %v", err)
	}
	return update
}

func (fixture *configUpdateFixture) mount(t *testing.T, role projectenv.MountRole) projectenv.MountConfig {
	t.Helper()
	mount, found := fixture.defaults.MountForRole(role)
	if !found {
		t.Fatalf("defaults have no %s mount", role)
	}
	return mount
}

func (fixture *configUpdateFixture) load(t *testing.T) projectenv.ProjectConfig {
	t.Helper()
	config, _, err := projectenv.LoadLayers(fixture.root, fixture.defaults)
	if err != nil {
		t.Fatal(err)
	}
	return config
}

func TestDetectConfigUpdateFindsMissingRolesAndTheirPorts(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	fixture.snapshot(t, "", projectenv.RoleOMPState, projectenv.RoleClineState)
	update := fixture.detect(t)
	wantRoles := []projectenv.MountConfig{
		fixture.mount(t, projectenv.RoleClineState), fixture.mount(t, projectenv.RoleOMPState),
	}
	if !reflect.DeepEqual(update.Roles, wantRoles) || !reflect.DeepEqual(update.Ports, OMPPortProposal{}) {
		t.Fatalf("update = %#v, want roles %#v and no ports", update, wantRoles)
	}

	// omp_state is not in config.toml yet, so its ports are found only over the configuration with it added.
	fixture.models(t, map[string]string{"strata": "http://127.0.0.1:47831/v1"})
	update = fixture.detect(t)
	wantPorts := OMPPortProposal{
		Section: map[string]int{"ollama": 11434, "strata": 47831},
		Added:   []ompconfig.PortCandidate{{Name: "strata", Host: "127.0.0.1", Port: 47831, Source: modelsSource}},
	}
	if !reflect.DeepEqual(update.Roles, wantRoles) || !reflect.DeepEqual(update.Ports, wantPorts) || update.Empty() {
		t.Fatalf("update = %#v, want roles %#v and ports %#v", update, wantRoles, wantPorts)
	}
}

func TestDetectConfigUpdateIsEmptyWhenNothingIsMissing(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{
		"complete snapshot": "",
		"no mounts key":     "[common]\nkeep_container = false\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fixture := newConfigUpdateFixture(t)
			if content == "" {
				fixture.snapshot(t, "")
			} else {
				fixture.write(t, fixture.configPath(), content)
			}
			if update := fixture.detect(t); !update.Empty() || update.Roles != nil {
				t.Fatalf("update = %#v, want empty", update)
			}
		})
	}
}

func TestApplyConfigUpdateAppendsRolesAndSection(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	before := fixture.snapshot(t, "", projectenv.RoleOMPState, projectenv.RoleClineState)
	fixture.models(t, map[string]string{"strata": "http://127.0.0.1:47831/v1"})
	if err := fixture.apply(fixture.detect(t)); err != nil {
		t.Fatalf("ApplyConfigUpdate() error = %v", err)
	}
	after, err := os.ReadFile(fixture.configPath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(after, before) {
		t.Fatalf("config.toml lost its existing bytes:\n%s", after)
	}
	config := fixture.load(t)
	if !reflect.DeepEqual(config.Common.Mounts, append(slices.Clone(fixture.snapshotMounts(t, before)),
		fixture.mount(t, projectenv.RoleClineState), fixture.mount(t, projectenv.RoleOMPState))) {
		t.Fatalf("mounts = %#v", config.Common.Mounts)
	}
	if want := map[string]int{"ollama": 11434, "strata": 47831}; !reflect.DeepEqual(config.HostPorts, want) {
		t.Fatalf("host_ports = %#v, want %#v", config.HostPorts, want)
	}
	if update := fixture.detect(t); !update.Empty() {
		t.Fatalf("second detection = %#v, want empty", update)
	}
}

// snapshotMounts decodes the mounts of a written snapshot.
func (fixture *configUpdateFixture) snapshotMounts(t *testing.T, content []byte) []projectenv.MountConfig {
	t.Helper()
	config, _, err := projectenv.LoadLayersWithLocal(fixture.root, fixture.defaults, content)
	if err != nil {
		t.Fatal(err)
	}
	return config.Common.Mounts
}

func TestApplyConfigUpdateInsertsIntoExistingSection(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	fixture.snapshot(t, "\n[host_ports]\nweb = 8080\n")
	fixture.models(t, map[string]string{"strata": "http://127.0.0.1:47831/v1"})
	if err := fixture.apply(fixture.detect(t)); err != nil {
		t.Fatalf("ApplyConfigUpdate() error = %v", err)
	}
	after, err := os.ReadFile(fixture.configPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(after), "\n[host_ports]\nstrata = 47831\nweb = 8080\n") {
		t.Fatalf("config.toml = %s, want strata inserted after the header", after)
	}
}

func TestApplyConfigUpdateRefusesInlineValueAndListsBlocks(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	content := "host_ports = { web = 8080 }\n"
	before := fixture.snapshot(t, "", projectenv.RoleOMPState)
	before = append([]byte(content), before...)
	fixture.write(t, fixture.configPath(), string(before))
	fixture.models(t, map[string]string{"strata": "http://127.0.0.1:47831/v1"})
	err := fixture.apply(fixture.detect(t))
	if err == nil {
		t.Fatal("ApplyConfigUpdate() error = nil, want a refusal")
	}
	for _, want := range []string{
		"cannot update .agents-safe/config.toml: ", "[host_ports] header", "by hand:", "[[common.mounts]]",
		`role = "omp_state"`, "# add these entries to the existing host_ports value\nstrata = 47831",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q", err, want)
		}
	}
	after, readErr := os.ReadFile(fixture.configPath())
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
	}
}

func TestApplyConfigUpdateFailsOnConfigurationThatDoesNotResolve(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	fixture.write(t, fixture.configPath(), "[common]\nmounts = []\n")
	err := fixture.apply(fixture.detect(t))
	if err == nil || !strings.Contains(err.Error(), "required mount role") {
		t.Fatalf("ApplyConfigUpdate() error = %v, want the resolution failure", err)
	}
}

// TestApplyConfigUpdateFailsWithTheParseError: a config.toml that does not parse fails with the parse error, which
// names the file, and not with a check over a configuration that never loaded; nothing is written.
func TestApplyConfigUpdateFailsWithTheParseError(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	fixture.write(t, fixture.configPath(), "[common\nimage = \"local:image\"\n")
	before := fixture.readConfig(t)
	err := fixture.apply(fixture.detect(t))
	const want = "cannot update .agents-safe/config.toml: parse project launcher config "
	if err == nil || !strings.HasPrefix(err.Error(), want) || strings.Contains(err.Error(), "by hand") {
		t.Fatalf("ApplyConfigUpdate() error = %v, want the parse error after %q", err, want)
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
	}
}

// clineSettings writes the host Cline MCP settings file a launch reads once cline_state is mounted.
func (fixture *configUpdateFixture) clineSettings(t *testing.T, content string) {
	t.Helper()
	fixture.write(t, filepath.Join(fixture.host.ClineHome, "data", "settings", "cline_mcp_settings.json"), content)
}

func (fixture *configUpdateFixture) readConfig(t *testing.T) []byte {
	t.Helper()
	content, err := os.ReadFile(fixture.configPath())
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// TestDetectConfigUpdateDropsRolesALaunchRejects: a role whose addition fails a launch is not offered, and the
// cause is kept for output; the roles that validate are still offered.
func TestDetectConfigUpdateDropsRolesALaunchRejects(t *testing.T) {
	t.Parallel()
	conflict := newConfigUpdateFixture(t)
	// A hand-written mount at the Cline target makes the cline_state mount conflict with it.
	conflict.snapshot(t, fmt.Sprintf("\n[[common.mounts]]\nrole = \"additional\"\nsource = %q\ntarget = %q\n"+
		"read_only = true\n", conflict.host.ClineHome, conflict.mount(t, projectenv.RoleClineState).Target),
		projectenv.RoleClineState, projectenv.RoleOMPState)
	update := conflict.detect(t)
	want := []projectenv.MountConfig{conflict.mount(t, projectenv.RoleOMPState)}
	if !reflect.DeepEqual(update.Roles, want) {
		t.Fatalf("roles = %#v, want only omp_state", update.Roles)
	}
	if len(update.Dropped) != 1 || update.Dropped[0].Role != projectenv.RoleClineState ||
		!strings.HasPrefix(update.Dropped[0].Cause, `conflicting mounts for target "~/.cline"`) {
		t.Fatalf("dropped = %#v, want cline_state with the conflict in ~/ form", update.Dropped)
	}

	// A malformed host Cline MCP file fails the launch's preflight once cline_state is mounted.
	preflight := newConfigUpdateFixture(t)
	preflight.snapshot(t, "", projectenv.RoleClineState)
	preflight.clineSettings(t, "{not json")
	update = preflight.detect(t)
	if update.Roles != nil || len(update.Dropped) != 1 || update.Dropped[0].Role != projectenv.RoleClineState ||
		!strings.Contains(update.Dropped[0].Cause, "~/.cline/data/settings/cline_mcp_settings.json") {
		t.Fatalf("update = %#v, want cline_state dropped with the settings file named", update)
	}
}

// TestDetectConfigUpdateOffersNoRoleOverConfigurationALaunchRejects: when the current configuration already fails a
// launch, no role addition can validate; the update offers none and drops none.
func TestDetectConfigUpdateOffersNoRoleOverConfigurationALaunchRejects(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	fixture.snapshot(t, "", projectenv.RoleClineState)
	fixture.write(t, filepath.Join(fixture.agentDir, "mcp.json"), "{not json")
	if update := fixture.detect(t); update.Roles != nil || update.Dropped != nil {
		t.Fatalf("update = %#v, want no roles", update)
	}
}

// TestApplyConfigUpdateRefusesRoleALaunchRejects: an update whose result fails the launch's MCP preflight is not
// written, and no blocks are offered for a hand edit that would fail the same way.
func TestApplyConfigUpdateRefusesRoleALaunchRejects(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	before := fixture.snapshot(t, "", projectenv.RoleClineState)
	fixture.clineSettings(t, "{not json")
	update := fixture.detect(t)
	update.Roles = []projectenv.MountConfig{fixture.mount(t, projectenv.RoleClineState)}
	err := fixture.apply(update)
	if err == nil || !strings.HasPrefix(err.Error(), "cannot update .agents-safe/config.toml: ") ||
		!strings.Contains(err.Error(), "cline_mcp_settings.json") || strings.Contains(err.Error(), "by hand") {
		t.Fatalf("ApplyConfigUpdate() error = %v, want the preflight cause without blocks", err)
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
	}
}

// TestApplyConfigUpdateFailsWhenDiscoverySkipsOnAConfigurationALaunchRejects: port discovery skipped because the
// current [host_ports] fails a new session; the update fails with that cause instead of saying "up to date".
func TestApplyConfigUpdateFailsWhenDiscoverySkipsOnAConfigurationALaunchRejects(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	before := fixture.snapshot(t, "\n[host_ports]\nweb = 9001\n")
	fixture.mcp(t, "http://127.0.0.1:9001/mcp")
	fixture.models(t, map[string]string{"strata": "http://127.0.0.1:47831/v1"})
	update := fixture.detect(t)
	if !update.Empty() || update.Ports.Skipped == "" {
		t.Fatalf("update = %#v, want only a skip", update)
	}
	err := fixture.apply(update)
	if err == nil || !strings.Contains(err.Error(), "both need container listener 127.0.0.1:9001") {
		t.Fatalf("ApplyConfigUpdate() error = %v, want the collision", err)
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
	}
}

// TestApplyConfigUpdateInsertsIntoCRLFIndentedSection: inserted lines take the table's indentation and the file's
// CRLF line ends, and every existing byte stays.
func TestApplyConfigUpdateInsertsIntoCRLFIndentedSection(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	snapshot := fixture.snapshot(t, "\n[\"host_ports\"] # forwarded\n  web = 8080\n")
	before := strings.ReplaceAll(string(snapshot), "\n", "\r\n")
	fixture.write(t, fixture.configPath(), before)
	fixture.models(t, map[string]string{"strata": "http://127.0.0.1:47831/v1"})
	if err := fixture.apply(fixture.detect(t)); err != nil {
		t.Fatalf("ApplyConfigUpdate() error = %v", err)
	}
	header := "[\"host_ports\"] # forwarded\r\n"
	want := strings.Replace(before, header, header+"  strata = 47831\r\n", 1)
	if after := fixture.readConfig(t); string(after) != want {
		t.Fatalf("config.toml = %q, want %q", after, want)
	}
	if update := fixture.detect(t); !update.Empty() {
		t.Fatalf("second detection = %#v, want empty", update)
	}
}

// TestApplyConfigUpdateHandAddBlocksOverCommonSection: when the text cannot be extended, the blocks to add by hand
// carry the complete section, which replaces the common.toml one.
func TestApplyConfigUpdateHandAddBlocksOverCommonSection(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	fixture.write(t, filepath.Join(fixture.root, projectenv.Directory, projectenv.CommonConfigName),
		"[host_ports]\nweb = 8080\n")
	// Inline mounts load, but a [[common.mounts]] block cannot be appended to them.
	var mounts []string
	for _, mount := range fixture.defaults.Common.Mounts {
		if mount.Role != projectenv.RoleOMPState {
			mounts = append(mounts, fmt.Sprintf("{ role = %q, source = %q, target = %q, read_only = %t }",
				mount.Role, mount.Source, mount.Target, mount.ReadOnly))
		}
	}
	before := "[common]\nmounts = [\n  " + strings.Join(mounts, ",\n  ") + ",\n]\n"
	fixture.write(t, fixture.configPath(), before)
	fixture.models(t, map[string]string{"strata": "http://127.0.0.1:47831/v1"})
	update := fixture.detect(t)
	if !update.Ports.FromCommon || len(update.Roles) != 1 {
		t.Fatalf("update = %#v, want omp_state and ports over the common.toml section", update)
	}
	err := fixture.apply(update)
	if err == nil {
		t.Fatal("ApplyConfigUpdate() error = nil, want a refusal")
	}
	want := "Add these blocks to .agents-safe/config.toml by hand:\n\n  [[common.mounts]]\n    role = \"omp_state\""
	section := "\n\n[host_ports]\n  strata = 47831\n  web = 8080"
	if !strings.Contains(err.Error(), want) || !strings.HasSuffix(err.Error(), section) {
		t.Fatalf("error = %q, want the role block and the complete section", err)
	}
	if after := fixture.readConfig(t); string(after) != before {
		t.Fatalf("config.toml changed:\n%s", after)
	}
}

// withoutRuntimeDir makes the fixture's terminal one without XDG_RUNTIME_DIR, where no host MCP channel can be made.
func (fixture *configUpdateFixture) withoutRuntimeDir() {
	fixture.input.LookupEnv = func(string) (string, bool) { return "", false }
}

const clineLoopbackServer = `{"mcpServers": {"idea": {"url": "http://127.0.0.1:64342/stream"}}}`

// noChannelRefusal starts the error --update gives where a cold launch would fail for want of a channel.
const noChannelRefusal = "cannot update .agents-safe/config.toml: XDG_RUNTIME_DIR is not set"

// TestDetectConfigUpdateDropsRoleThatNeedsAnUnavailableChannel: a role that brings the first MCP endpoint makes the
// channel required, so without one a cold launch fails and the role is dropped with that launch's error; with a
// channel the same role is added.
func TestDetectConfigUpdateDropsRoleThatNeedsAnUnavailableChannel(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	before := fixture.snapshot(t, "", projectenv.RoleClineState)
	fixture.clineSettings(t, clineLoopbackServer)
	fixture.withoutRuntimeDir()
	update := fixture.detect(t)
	if update.Roles != nil || len(update.Dropped) != 1 || update.Dropped[0].Role != projectenv.RoleClineState ||
		!strings.HasPrefix(update.Dropped[0].Cause, "XDG_RUNTIME_DIR is not set") {
		t.Fatalf("update = %#v, want cline_state dropped with the channel error", update)
	}
	err := fixture.apply(update)
	if err != nil {
		t.Fatalf("ApplyConfigUpdate() error = %v", err)
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
	}

	withChannel := newConfigUpdateFixture(t)
	withChannel.snapshot(t, "", projectenv.RoleClineState)
	withChannel.clineSettings(t, clineLoopbackServer)
	update = withChannel.detect(t)
	want := []projectenv.MountConfig{withChannel.mount(t, projectenv.RoleClineState)}
	if !reflect.DeepEqual(update.Roles, want) || update.Dropped != nil {
		t.Fatalf("update = %#v, want cline_state added", update)
	}
	err = withChannel.apply(update)
	if err != nil {
		t.Fatalf("ApplyConfigUpdate() error = %v", err)
	}
	if !slices.Contains(withChannel.load(t).Common.Mounts, want[0]) {
		t.Fatal("cline_state was not written")
	}
}

// TestApplyConfigUpdateRefusesRoleThatNeedsAnUnavailableChannel: the result of an update must pass the channel
// check a cold launch from this terminal applies.
func TestApplyConfigUpdateRefusesRoleThatNeedsAnUnavailableChannel(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	before := fixture.snapshot(t, "", projectenv.RoleClineState)
	fixture.clineSettings(t, clineLoopbackServer)
	fixture.withoutRuntimeDir()
	update := fixture.detect(t)
	update.Roles = []projectenv.MountConfig{fixture.mount(t, projectenv.RoleClineState)}
	err := fixture.apply(update)
	if err == nil || !strings.HasPrefix(err.Error(), noChannelRefusal) {
		t.Fatalf("ApplyConfigUpdate() error = %v, want the channel error", err)
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
	}
}

// TestApplyConfigUpdateFailsOnConfigurationThatNeedsAnUnavailableChannel: a current configuration a cold launch from
// this terminal already rejects offers nothing, and --update fails with the launch's cause.
func TestApplyConfigUpdateFailsOnConfigurationThatNeedsAnUnavailableChannel(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	before := fixture.snapshot(t, "")
	fixture.clineSettings(t, clineLoopbackServer)
	fixture.withoutRuntimeDir()
	update := fixture.detect(t)
	if !update.Empty() || update.Dropped != nil {
		t.Fatalf("update = %#v, want nothing", update)
	}
	err := fixture.apply(update)
	if err == nil || !strings.HasPrefix(err.Error(), noChannelRefusal) {
		t.Fatalf("ApplyConfigUpdate() error = %v, want the channel error", err)
	}
	if after := fixture.readConfig(t); !bytes.Equal(before, after) {
		t.Fatalf("config.toml changed:\n%s", after)
	}
}

// TestApplyConfigUpdateWithoutChannelForBuiltinPortOnly: the built-in port alone does not need the channel, so a
// cold launch only warns and an update is not refused for it.
func TestApplyConfigUpdateWithoutChannelForBuiltinPortOnly(t *testing.T) {
	t.Parallel()
	fixture := newConfigUpdateFixture(t)
	fixture.snapshot(t, "", projectenv.RoleClineState)
	fixture.withoutRuntimeDir()
	update := fixture.detect(t)
	want := []projectenv.MountConfig{fixture.mount(t, projectenv.RoleClineState)}
	if !reflect.DeepEqual(update.Roles, want) || update.Dropped != nil {
		t.Fatalf("update = %#v, want cline_state added", update)
	}
	if err := fixture.apply(update); err != nil {
		t.Fatalf("ApplyConfigUpdate() error = %v", err)
	}
	if !slices.Contains(fixture.load(t).Common.Mounts, want[0]) {
		t.Fatal("cline_state was not written")
	}
}

// apply runs ApplyConfigUpdate.
func (fixture *configUpdateFixture) apply(update ConfigUpdate) error {
	return ApplyConfigUpdate(update)
}
