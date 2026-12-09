package ompconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// portFixture is a host home with OMP's agent directory and a worktree, the two places candidates come from.
type portFixture struct {
	home     string
	agentDir string
	worktree string
}

func newPortFixture(t *testing.T) portFixture {
	t.Helper()
	base := t.TempDir()
	fixture := portFixture{
		home:     filepath.Join(base, "home"),
		agentDir: filepath.Join(base, "home", ".omp", "agent"),
		worktree: filepath.Join(base, "worktree"),
	}
	for _, dir := range []string{fixture.agentDir, fixture.worktree} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return fixture
}

func (fixture portFixture) write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (fixture portFixture) read(t *testing.T) ([]PortCandidate, []string) {
	t.Helper()
	return ReadPortCandidates(fixture.agentDir, fixture.worktree)
}

const modelsSource = "~/.omp/agent/models.yml"

func TestReadPortCandidatesLoopbackSpellings(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), `providers:
  zeta:
    baseUrl: http://localhost:4001/v1
  alpha:
    baseUrl: http://127.0.0.1:4002
  ipv6:
    baseUrl: http://[::1]:4003/api
  other-loopback:
    baseUrl: http://127.0.0.2:4004/v1
  remote:
    baseUrl: https://api.example.com/v1
  lan:
    baseUrl: http://192.168.1.5:4006/v1
  unspecified:
    baseUrl: http://0.0.0.0:4007/v1
`)
	candidates, warnings := fixture.read(t)
	want := []PortCandidate{
		{Name: "zeta", Host: "localhost", Port: 4001, Source: modelsSource},
		{Name: "alpha", Host: "127.0.0.1", Port: 4002, Source: modelsSource},
		{Name: "ipv6", Host: "::1", Port: 4003, Source: modelsSource},
	}
	if !reflect.DeepEqual(candidates, want) {
		t.Fatalf("candidates = %#v, want %#v", candidates, want)
	}
	wantWarnings := []string{
		modelsSource + ": 127.0.0.2:4004 is a loopback address [host_ports] does not serve; not proposed",
	}
	if !reflect.DeepEqual(warnings, wantWarnings) {
		t.Fatalf("warnings = %#v, want %#v", warnings, wantWarnings)
	}
}

func TestReadPortCandidatesProviderAndModelBaseURL(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), `providers:
  strata:
    baseUrl: http://127.0.0.1:47831/v1
    api: openai-completions
    models:
      - id: small
        baseUrl: http://localhost:47832/v1
      - id: same-port
        baseUrl: http://localhost:47831/v1
      - id: inherits
  plain:
    baseUrl: http://localhost/v1
  secure:
    baseUrl: HTTPS://LOCALHOST/v1
`)
	candidates, warnings := fixture.read(t)
	want := []PortCandidate{
		{Name: "strata", Host: "127.0.0.1", Port: 47831, Source: modelsSource},
		{Name: "strata", Host: "localhost", Port: 47832, Source: modelsSource},
		{Name: "plain", Host: "localhost", Port: 80, Source: modelsSource},
		{Name: "secure", Host: "localhost", Port: 443, Source: modelsSource},
	}
	if !reflect.DeepEqual(candidates, want) || len(warnings) != 0 {
		t.Fatalf("candidates = %#v, warnings = %#v; want %#v", candidates, warnings, want)
	}
}

func TestReadPortCandidatesModelsYAMLFallback(t *testing.T) {
	t.Parallel()
	only := newPortFixture(t)
	only.write(t, filepath.Join(only.agentDir, "models.yaml"), "providers:\n  a:\n    baseUrl: http://localhost:5001\n")
	candidates, _ := only.read(t)
	want := []PortCandidate{{Name: "a", Host: "localhost", Port: 5001, Source: "~/.omp/agent/models.yaml"}}
	if !reflect.DeepEqual(candidates, want) {
		t.Fatalf("models.yaml only: candidates = %#v, want %#v", candidates, want)
	}

	both := newPortFixture(t)
	both.write(t, filepath.Join(both.agentDir, "models.yml"), "providers:\n  a:\n    baseUrl: http://localhost:5001\n")
	both.write(t, filepath.Join(both.agentDir, "models.yaml"), "providers:\n  b:\n    baseUrl: http://localhost:5002\n")
	candidates, _ = both.read(t)
	want = []PortCandidate{{Name: "a", Host: "localhost", Port: 5001, Source: modelsSource}}
	if !reflect.DeepEqual(candidates, want) {
		t.Fatalf("both files: candidates = %#v, want %#v", candidates, want)
	}
}

func TestReadPortCandidatesUnparsableModelsWarns(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), "providers: [unclosed\n")
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"), "LITELLM_BASE_URL=http://localhost:4000\n")
	candidates, warnings := fixture.read(t)
	want := []PortCandidate{{Name: "litellm", Host: "localhost", Port: 4000, Source: "~/.omp/agent/.env"}}
	if !reflect.DeepEqual(candidates, want) {
		t.Fatalf("candidates = %#v, want %#v", candidates, want)
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], modelsSource+" ") {
		t.Fatalf("warnings = %#v, want one naming %s", warnings, modelsSource)
	}
}

func TestReadPortCandidatesUnreadableSourceWarns(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	path := filepath.Join(fixture.worktree, ".env")
	fixture.write(t, path, "OPENAI_BASE_URL=http://localhost:5001\n")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	candidates, warnings := fixture.read(t)
	if len(candidates) != 0 || len(warnings) != 1 || !strings.HasPrefix(warnings[0], ".env ") {
		t.Fatalf("candidates = %#v, warnings = %#v; want one warning naming .env", candidates, warnings)
	}
	if strings.Contains(warnings[0], fixture.worktree) {
		t.Fatalf("warning %q carries an absolute path", warnings[0])
	}
}

func TestReadPortCandidatesEnvPrecedence(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.worktree, ".env"), "OPENAI_BASE_URL=http://localhost:5001/v1\n")
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"),
		"OPENAI_BASE_URL=http://localhost:5002/v1\nLITELLM_BASE_URL=http://127.0.0.1:5003\n")
	// A session's OMP reads neither of these, so their ports would be forwarded and never used.
	fixture.write(t, filepath.Join(fixture.home, ".omp", ".env"), "SEARXNG_ENDPOINT=http://localhost:5004\n")
	fixture.write(t, filepath.Join(fixture.home, ".env"), "BIFROST_BASE_URL=http://localhost:5005\n")
	candidates, warnings := fixture.read(t)
	want := []PortCandidate{
		{Name: "litellm", Host: "127.0.0.1", Port: 5003, Source: "~/.omp/agent/.env"},
		{Name: "openai", Host: "localhost", Port: 5001, Source: ".env"},
	}
	if !reflect.DeepEqual(candidates, want) || len(warnings) != 0 {
		t.Fatalf("candidates = %#v, warnings = %#v; want %#v", candidates, warnings, want)
	}
}

// TestReadPortCandidatesEmptyValueFallsThrough follows OMP, which applies a file value only while the variable is
// still empty: an empty worktree value does not hide the agent directory value.
func TestReadPortCandidatesEmptyValueFallsThrough(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.worktree, ".env"), "OPENAI_BASE_URL=\nLITELLM_BASE_URL=\"\"\n")
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"),
		"OPENAI_BASE_URL=http://localhost:4000/v1\nLITELLM_BASE_URL=http://localhost:4001\n")
	candidates, warnings := fixture.read(t)
	want := []PortCandidate{
		{Name: "litellm", Host: "localhost", Port: 4001, Source: "~/.omp/agent/.env"},
		{Name: "openai", Host: "localhost", Port: 4000, Source: "~/.omp/agent/.env"},
	}
	if !reflect.DeepEqual(candidates, want) || len(warnings) != 0 {
		t.Fatalf("candidates = %#v, warnings = %#v; want %#v", candidates, warnings, want)
	}
}

func TestReadPortCandidatesVariableNamesAndOrder(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"), strings.Join([]string{
		"OPENAI_BASE_URL=http://localhost:6010",
		"ANTHROPIC_BASE_URL=http://localhost:6009",
		"SEARXNG_ENDPOINT=http://localhost:6008",
		"HINDSIGHT_API_URL=http://localhost:6007",
		"BIFROST_BASE_URL=http://localhost:6006",
		"LITELLM_BASE_URL=http://localhost:6005",
		"LLAMA_CPP_BASE_URL=http://localhost:6004",
		"LM_STUDIO_BASE_URL=http://localhost:6003",
		"OLLAMA_BASE_URL=http://localhost:6001",
		"OPENAI_API_KEY=http://localhost:6099",
	}, "\n")+"\n")
	candidates, _ := fixture.read(t)
	var got []string
	for _, candidate := range candidates {
		got = append(got, fmt.Sprintf("%s=%d", candidate.Name, candidate.Port))
	}
	want := []string{
		"ollama=6001", "lm_studio=6003", "llama_cpp=6004", "litellm=6005", "bifrost=6006",
		"hindsight=6007", "searxng=6008", "anthropic=6009", "openai=6010",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
}

func TestReadPortCandidatesOllamaHost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		value string
		host  string
		port  int
	}{
		{"localhost:11500", "localhost", 11500},
		{":11600", "127.0.0.1", 11600},
		{"localhost", "localhost", 11434},
		{"http://localhost", "localhost", 11434},
		{"https://localhost", "localhost", 443},
		{"//127.0.0.1:11700", "127.0.0.1", 11700},
		{"[::1]:11800", "::1", 11800},
		{`"localhost:11900" # gpu`, "localhost", 11900},
	}
	for _, test := range tests {
		t.Run(test.value, func(t *testing.T) {
			t.Parallel()
			fixture := newPortFixture(t)
			fixture.write(t, filepath.Join(fixture.agentDir, ".env"), "OLLAMA_HOST="+test.value+"\n")
			candidates, warnings := fixture.read(t)
			want := []PortCandidate{{Name: "ollama", Host: test.host, Port: test.port, Source: "~/.omp/agent/.env"}}
			if !reflect.DeepEqual(candidates, want) || len(warnings) != 0 {
				t.Fatalf("candidates = %#v, warnings = %#v; want %#v", candidates, warnings, want)
			}
		})
	}
}

func TestReadPortCandidatesOllamaBaseURLWinsOverHost(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.worktree, ".env"), "OLLAMA_HOST=localhost:11500\n")
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"), "OLLAMA_BASE_URL=http://localhost:11600\n")
	candidates, _ := fixture.read(t)
	want := []PortCandidate{{Name: "ollama", Host: "localhost", Port: 11600, Source: "~/.omp/agent/.env"}}
	if !reflect.DeepEqual(candidates, want) {
		t.Fatalf("candidates = %#v, want %#v", candidates, want)
	}
}

func TestReadPortCandidatesIgnoresCommandsAndExpansion(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), `providers:
  command:
    baseUrl: "!echo http://localhost:7001"
  expansion:
    baseUrl: http://localhost:${PORT}/v1
  number:
    baseUrl: 7003
  bad-port:
    baseUrl: http://localhost:70000
  not-http:
    baseUrl: ws://localhost:7005
`)
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"),
		"OPENAI_BASE_URL=!pass show endpoint\nLITELLM_BASE_URL=$LITELLM\nOLLAMA_HOST=localhost:$PORT\n")
	candidates, warnings := fixture.read(t)
	if len(candidates) != 0 || len(warnings) != 0 {
		t.Fatalf("candidates = %#v, warnings = %#v; want none", candidates, warnings)
	}
}

func TestReadPortCandidatesOnePortOneCandidate(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"),
		"providers:\n  local-llm:\n    baseUrl: http://127.0.0.1:11434/v1\n")
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"), "OLLAMA_HOST=localhost\n")
	candidates, _ := fixture.read(t)
	want := []PortCandidate{{Name: "local_llm", Host: "127.0.0.1", Port: 11434, Source: modelsSource}}
	if !reflect.DeepEqual(candidates, want) {
		t.Fatalf("candidates = %#v, want %#v", candidates, want)
	}
}

// TestReadPortCandidatesNameSanitizing: candidates keep their base names; the proposal makes them unique against
// the effective [host_ports] names as well.
func TestReadPortCandidatesNameSanitizing(t *testing.T) {
	t.Parallel()
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), `providers:
  My-Provider.v2:
    baseUrl: http://localhost:8001
  ollama:
    baseUrl: http://localhost:8002
  Ollama:
    baseUrl: http://localhost:8003
`)
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"), "OLLAMA_BASE_URL=http://localhost:8004\n")
	candidates, _ := fixture.read(t)
	var got []string
	for _, candidate := range candidates {
		got = append(got, fmt.Sprintf("%s=%d", candidate.Name, candidate.Port))
	}
	want := []string{"my_provider_v2=8001", "ollama=8002", "ollama=8003", "ollama=8004"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
}

func TestReadPortCandidatesNeverOutputsSecrets(t *testing.T) {
	t.Parallel()
	const secret = "sk-very-secret-value"
	fixture := newPortFixture(t)
	fixture.write(t, filepath.Join(fixture.agentDir, "models.yml"), `providers:
  strata:
    baseUrl: http://user:`+secret+`@127.0.0.1:47831/v1?key=`+secret+`
    apiKey: `+secret+`
    headers:
      Authorization: Bearer `+secret+`
  odd:
    baseUrl: http://`+secret+`@127.0.0.2:47833/v1
`)
	fixture.write(t, filepath.Join(fixture.worktree, ".env"), "OPENAI_API_KEY="+secret+"\n")
	fixture.write(t, filepath.Join(fixture.agentDir, ".env"),
		"ANTHROPIC_API_KEY="+secret+"\nOPENAI_BASE_URL=http://localhost:5001/"+secret+"\n")
	candidates, warnings := fixture.read(t)
	if len(candidates) != 2 || len(warnings) != 1 {
		t.Fatalf("candidates = %#v, warnings = %#v; want two candidates and one warning", candidates, warnings)
	}
	if output := fmt.Sprintf("%#v %#v", candidates, warnings); strings.Contains(output, secret) {
		t.Fatalf("output carries a secret: %s", output)
	}
}
