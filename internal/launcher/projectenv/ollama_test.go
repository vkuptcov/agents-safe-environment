package projectenv

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestLoadOllamaAndClineSections(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeConfig(t, root, `
[ollama]
mode = "on"
url = "http://localhost:11500"

[cline]
arguments = ["--plan"]
ollama_enabled = false

[codex]
ollama_enabled = true
`)
	config, err := loadConfig(root, typedDefaults(t))
	if err != nil {
		t.Fatal(err)
	}
	if config.Ollama != (OllamaConfig{Mode: OllamaModeOn, URL: "http://localhost:11500"}) {
		t.Errorf("ollama = %#v, want configured values", config.Ollama)
	}
	if want := []string{"--plan"}; !reflect.DeepEqual(config.Cline.Arguments, want) {
		t.Errorf("cline arguments = %#v, want %#v", config.Cline.Arguments, want)
	}
	if config.Cline.OllamaEnabled {
		t.Error("cline.ollama_enabled = true, want explicit false")
	}
	if !config.Codex.OllamaEnabled {
		t.Error("codex.ollama_enabled = false, want explicit true")
	}
	if config.Claude.OllamaEnabled || config.Agents.OllamaEnabled {
		t.Error("omitted product keys must retain their false defaults")
	}
}

func TestLoadOllamaSectionsKeepDefaultsWhenOmitted(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeConfig(t, root, "[common]\nimage = \"configured:image\"\n")
	config, err := loadConfig(root, typedDefaults(t))
	if err != nil {
		t.Fatal(err)
	}
	if config.Ollama != (OllamaConfig{Mode: OllamaModeAuto, URL: DefaultOllamaURL}) {
		t.Errorf("ollama = %#v, want defaults", config.Ollama)
	}
	if !config.Cline.OllamaEnabled {
		t.Error("cline.ollama_enabled default must remain true")
	}
}

func TestOllamaConfigValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "empty mode", content: "[ollama]\nmode = \"\"\n", want: "ollama.mode"},
		{name: "unknown mode", content: "[ollama]\nmode = \"sometimes\"\n", want: "ollama.mode"},
		{name: "empty url", content: "[ollama]\nurl = \"\"\n", want: "ollama.url"},
		{name: "unsupported scheme", content: "[ollama]\nurl = \"ftp://127.0.0.1:11434\"\n", want: "ollama.url"},
		{name: "missing host", content: "[ollama]\nurl = \"http://:11434\"\n", want: "ollama.url"},
		{name: "unparsable", content: "[ollama]\nurl = \"http://[::1\"\n", want: "ollama.url"},
		{name: "LAN port too large", content: "[ollama]\nurl = \"http://192.168.1.10:70000\"\n", want: "ollama.url"},
		{name: "loopback port zero", content: "[ollama]\nurl = \"http://127.0.0.1:0\"\n", want: "ollama.url"},
		{name: "unsafe Cline argument", content: "[cline]\narguments = [\"line\\nbreak\"]\n", want: "cline.arguments"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeConfig(t, root, test.content)
			_, err := loadConfig(root, typedDefaults(t))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Load() error = %v, want %q", err, test.want)
			}
		})
	}
	for _, valid := range []string{"https://ollama.lan", "http://[::1]:11434", "http://localhost:11434/v1"} {
		t.Run("valid "+valid, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeConfig(t, root, "[ollama]\nurl = \""+valid+"\"\n")
			if _, err := loadConfig(root, typedDefaults(t)); err != nil {
				t.Fatalf("Load() error = %v, want valid URL", err)
			}
		})
	}
}

func TestEncodeCommonIncludesOllamaAndCline(t *testing.T) {
	t.Parallel()
	var encoded bytes.Buffer
	if err := EncodeCommon(typedDefaults(t), &encoded); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"[cline]", "[ollama]", `mode = "auto"`, `url = "` + DefaultOllamaURL + `"`, "ollama_enabled = true",
	} {
		if !strings.Contains(encoded.String(), want) {
			t.Errorf("EncodeCommon() = %q, want %q", encoded.String(), want)
		}
	}
	root := t.TempDir()
	writeLayer(t, root, CommonConfigName, encoded.String())
	if _, err := loadConfig(root, typedDefaults(t)); err != nil {
		t.Fatalf("encoded common.toml must load: %v", err)
	}
}

func TestResolveOllamaRequest(t *testing.T) {
	t.Parallel()
	enabled, disabled := true, false
	tests := []struct {
		name     string
		mode     OllamaMode
		codexKey bool
		product  Product
		override *bool
		want     bool
	}{
		{name: "auto cline default", mode: OllamaModeAuto, product: ProductCline, want: true},
		{name: "auto codex default", mode: OllamaModeAuto, product: ProductCodex, want: false},
		{name: "auto claude default", mode: OllamaModeAuto, product: ProductClaude, want: false},
		{name: "auto agents default", mode: OllamaModeAuto, product: ProductAgents, want: false},
		{name: "auto codex key", mode: OllamaModeAuto, codexKey: true, product: ProductCodex, want: true},
		{name: "auto codex key leaves claude", mode: OllamaModeAuto, codexKey: true, product: ProductClaude},
		{name: "on overrides keys", mode: OllamaModeOn, product: ProductClaude, want: true},
		{name: "off overrides keys", mode: OllamaModeOff, product: ProductCline, want: false},
		{name: "cli beats off", mode: OllamaModeOff, product: ProductCodex, override: &enabled, want: true},
		{name: "cli beats on", mode: OllamaModeOn, product: ProductCline, override: &disabled, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			config := typedDefaults(t)
			config.Ollama.Mode = test.mode
			config.Codex.OllamaEnabled = test.codexKey
			url, requested := ResolveOllamaRequest(config, test.product, test.override)
			if requested != test.want {
				t.Fatalf("requested = %v, want %v", requested, test.want)
			}
			if requested && url != DefaultOllamaURL || !requested && url != "" {
				t.Fatalf("url = %q, want the configured URL only when requested", url)
			}
		})
	}
}
