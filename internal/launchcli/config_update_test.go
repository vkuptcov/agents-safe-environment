package launchcli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/ompconfig"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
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
	config := fixture.defaults
	omit := func(mount projectenv.MountConfig) bool { return slices.Contains(omitted, mount.Role) }
	config.Common.Mounts = slices.DeleteFunc(slices.Clone(config.Common.Mounts), omit)
	var content bytes.Buffer
	if err := projectenv.EncodeLocal(config, &content); err != nil {
		t.Fatal(err)
	}
	content.WriteString(extra)
	fixture.write(t, fixture.configPath(), content.String())
	return content.Bytes()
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
	for _, mount := range fixture.defaults.Common.Mounts {
		if mount.Role == role {
			return mount
		}
	}
	t.Fatalf("defaults have no %s mount", role)
	return projectenv.MountConfig{}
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
	if err := ApplyConfigUpdate(fixture.input.Project, fixture.host, fixture.detect(t)); err != nil {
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
	if err := ApplyConfigUpdate(fixture.input.Project, fixture.host, fixture.detect(t)); err != nil {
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
	err := ApplyConfigUpdate(fixture.input.Project, fixture.host, fixture.detect(t))
	if err == nil {
		t.Fatal("ApplyConfigUpdate() error = nil, want a refusal")
	}
	for _, want := range []string{
		"cannot update .agents-safe/config.toml: ", "[host_ports] header", "[[common.mounts]]",
		`role = "omp_state"`, "strata = 47831",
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
	err := ApplyConfigUpdate(fixture.input.Project, fixture.host, ConfigUpdate{})
	if err == nil || !strings.Contains(err.Error(), "required mount role") {
		t.Fatalf("ApplyConfigUpdate() error = %v, want the resolution failure", err)
	}
}
