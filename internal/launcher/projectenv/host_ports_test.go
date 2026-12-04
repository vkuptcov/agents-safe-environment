package projectenv

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestResolveHostPortsBuiltinDefault(t *testing.T) {
	t.Parallel()
	ports, builtin := ResolveHostPorts(ProjectConfig{})
	want := []HostPort{{Name: "ollama", Port: 11434}}
	if !builtin || !reflect.DeepEqual(ports, want) {
		t.Fatalf("ResolveHostPorts() = %v, %v; want %v, true", ports, builtin, want)
	}
}

func TestResolveHostPortsSortsSectionEntries(t *testing.T) {
	t.Parallel()
	ports, builtin := ResolveHostPorts(ProjectConfig{HostPorts: map[string]int{"stratallm": 4000, "ollama": 11435}})
	want := []HostPort{{Name: "ollama", Port: 11435}, {Name: "stratallm", Port: 4000}}
	if builtin || !reflect.DeepEqual(ports, want) {
		t.Fatalf("ResolveHostPorts() = %v, %v; want %v, false", ports, builtin, want)
	}
}

func TestResolveHostPortsEmptySectionForwardsNothing(t *testing.T) {
	t.Parallel()
	ports, builtin := ResolveHostPorts(ProjectConfig{HostPorts: map[string]int{}})
	if builtin || len(ports) != 0 {
		t.Fatalf("ResolveHostPorts() = %v, %v; want empty, false", ports, builtin)
	}
}

func loadHostPortLayers(t *testing.T, common string, local string) (ProjectConfig, []string, error) {
	t.Helper()
	root := t.TempDir()
	if common != "" {
		writeCommonConfig(t, root, common)
	}
	if local != "" {
		writeConfig(t, root, local)
	}
	return LoadLayers(root, typedDefaults(t))
}

func TestHostPortsLayers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		common string
		local  string
		want   map[string]int
	}{
		{"none", "", "", nil},
		{"common only", "[host_ports]\nollama = 11434\nllm = 4000\n", "", map[string]int{"ollama": 11434, "llm": 4000}},
		{"local only", "", "[host_ports]\nllm = 4000\n", map[string]int{"llm": 4000}},
		{"local replaces common", "[host_ports]\nollama = 11434\nllm = 4000\n", "[host_ports]\nother = 5000\n",
			map[string]int{"other": 5000}},
		{"empty local cancels common", "[host_ports]\nollama = 11434\n", "[host_ports]\n", map[string]int{}},
		{"empty common only", "[host_ports]\n", "", map[string]int{}},
		{"local without section keeps common", "[host_ports]\nllm = 4000\n", "[common]\nkeep_container = true\n",
			map[string]int{"llm": 4000}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			config, _, err := loadHostPortLayers(t, test.common, test.local)
			if err != nil {
				t.Fatal(err)
			}
			if (config.HostPorts == nil) != (test.want == nil) || !reflect.DeepEqual(config.HostPorts, test.want) {
				t.Fatalf("HostPorts = %#v, want %#v", config.HostPorts, test.want)
			}
		})
	}
}

func TestHostPortsOverrideWarning(t *testing.T) {
	t.Parallel()
	_, warnings, err := loadHostPortLayers(t, "[host_ports]\nllm = 4000\n", "[host_ports]\nllm = 4001\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`config.toml overrides common.toml for "host_ports"`}
	if !reflect.DeepEqual(warnings, want) {
		t.Fatalf("warnings = %#v, want %#v", warnings, want)
	}
	_, warnings, err = loadHostPortLayers(t, "[host_ports]\nllm = 4000\n", "[host_ports]\nllm = 4000\n")
	if err != nil || len(warnings) != 0 {
		t.Fatalf("equal sections: warnings = %#v, err = %v", warnings, err)
	}
}

func TestHostPortsValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		local string
		want  string
	}{
		{"zero", "[host_ports]\nllm = 0\n", "llm"},
		{"too large", "[host_ports]\nllm = 65536\n", "llm"},
		{"string", "[host_ports]\nllm = \"4000\"\n", ""},
		{"dash", "[host_ports]\nmy-llm = 4000\n", "my-llm"},
		{"upper", "[host_ports]\nLLM = 4000\n", "LLM"},
		{"duplicate", "[host_ports]\na = 4000\nb = 4000\n", "host_ports.a and host_ports.b"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := loadHostPortLayers(t, "", test.local)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("err = %v, want it to contain %q", err, test.want)
			}
		})
	}
}

func TestValidateRejectsGoBuiltHostPorts(t *testing.T) {
	t.Parallel()
	for _, hostPorts := range []map[string]int{{"": 4000}, {"Up": 4000}, {"a-b": 4000}, {"x": 0}, {"x": 65536}} {
		config := typedDefaults(t)
		config.HostPorts = hostPorts
		if err := Validate(config); err == nil {
			t.Errorf("Validate(%v) = nil, want error", hostPorts)
		}
	}
}

func TestNoHostPortsSwitch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		common string
		local  string
		want   bool
	}{
		{"canonical common", "[common]\nno_host_ports = true\n", "", true},
		{"canonical local", "", "[common]\nno_host_ports = true\n", true},
		{"alias true in common", "[common]\nno_host_mcp = true\n", "", true},
		{"alias true in local", "", "[common]\nno_host_mcp = true\n", true},
		{"alias false in common", "[common]\nno_host_mcp = false\n", "", false},
		{"alias false in local", "", "[common]\nno_host_mcp = false\n", false},
		{"local false over common alias true", "[common]\nno_host_mcp = true\n", "[common]\nno_host_ports = false\n", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			config, _, err := loadHostPortLayers(t, test.common, test.local)
			if err != nil {
				t.Fatal(err)
			}
			if config.Common.NoHostPorts != test.want {
				t.Fatalf("NoHostPorts = %v, want %v", config.Common.NoHostPorts, test.want)
			}
		})
	}
}

func TestNoHostPortsAliasIsSilentButOverrideWarns(t *testing.T) {
	t.Parallel()
	_, warnings, err := loadHostPortLayers(t, "[common]\nno_host_mcp = true\n", "")
	if err != nil || len(warnings) != 0 {
		t.Fatalf("alias alone: warnings = %#v, err = %v", warnings, err)
	}
	_, warnings, err = loadHostPortLayers(t, "[common]\nno_host_mcp = true\n", "[common]\nno_host_ports = false\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`config.toml overrides common.toml for "common.no_host_ports"`}
	if !reflect.DeepEqual(warnings, want) {
		t.Fatalf("warnings = %#v, want %#v", warnings, want)
	}
}

func TestNoHostPortsBothSpellingsInOneFileFail(t *testing.T) {
	t.Parallel()
	for _, content := range []string{
		"[common]\nno_host_mcp = true\nno_host_ports = false\n",
		"[common]\nno_host_mcp = true\nno_host_ports = true\n",
	} {
		_, _, err := loadHostPortLayers(t, "", content)
		if err == nil || !strings.Contains(err.Error(), "common.no_host_ports") {
			t.Fatalf("err = %v, want one naming common.no_host_ports", err)
		}
	}
}

func TestEncodersWriteCanonicalSwitchAndNoHostPortsSection(t *testing.T) {
	t.Parallel()
	config := typedDefaults(t)
	config.HostPorts = map[string]int{"llm": 4000}
	for name, encode := range map[string]func(ProjectConfig, *bytes.Buffer) error{
		"common": func(c ProjectConfig, b *bytes.Buffer) error { return EncodeCommon(c, b) },
		"local":  func(c ProjectConfig, b *bytes.Buffer) error { return EncodeLocal(c, b) },
	} {
		var out bytes.Buffer
		if err := encode(config, &out); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if name == "common" && !strings.Contains(text, "no_host_ports") {
			t.Errorf("%s output lacks no_host_ports:\n%s", name, text)
		}
		if strings.Contains(text, "no_host_mcp") || strings.Contains(text, "host_ports]") {
			t.Errorf("%s output has no_host_mcp or [host_ports]:\n%s", name, text)
		}
	}
}
