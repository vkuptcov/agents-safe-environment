package dockercli

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestBuildExecArgsPreservesCommandArguments(t *testing.T) {
	t.Parallel()
	containerID := strings.Repeat("a", 64)
	request := ExecRequest{
		ContainerID: containerID,
		User:        "1000:1001",
		WorkingDir:  "/project/nested",
		Environment: []KeyValue{
			{Key: "HOME", Value: "/home/developer"},
			{Key: "CODEX_HOME", Value: "/home/developer/.codex"},
		},
		Command:     []string{"agents-safe-session", "run", "--", "printf", "value with spaces", ""},
		Interactive: true,
		AllocateTTY: true,
	}

	got, err := BuildExecArgs(request)
	if err != nil {
		t.Fatalf("BuildExecArgs() error = %v", err)
	}
	want := []string{
		"exec", "--interactive", "--tty",
		"--user", "1000:1001",
		"--env", "HOME=/home/developer",
		"--env", "CODEX_HOME=/home/developer/.codex",
		"--workdir", "/project/nested",
		containerID,
		"agents-safe-session", "run", "--", "printf", "value with spaces", "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BuildExecArgs() = %#v, want %#v", got, want)
	}
}

func TestExecOutputReturnsCombinedOutput(t *testing.T) {
	t.Parallel()
	containerID := strings.Repeat("c", 64)
	runner := &fakeRunner{output: []byte("ss output\n#agents-safe-nested\n")}
	got, err := New("docker", runner).ExecOutput(context.Background(), ExecRequest{
		ContainerID: containerID,
		User:        "0",
		WorkingDir:  "/",
		Command:     []string{"bash", "-c", "ss -H -l -t -u -n -p"},
	})
	if err != nil {
		t.Fatalf("ExecOutput() error = %v", err)
	}
	if string(got) != "ss output\n#agents-safe-nested\n" {
		t.Fatalf("ExecOutput() = %q, want combined output", got)
	}
	want := []string{"exec", "--user", "0", "--workdir", "/", containerID, "bash", "-c", "ss -H -l -t -u -n -p"}
	if !reflect.DeepEqual(runner.args, want) {
		t.Fatalf("argv = %#v, want %#v", runner.args, want)
	}
}

func TestExecOutputFailureWrapsOutput(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{
		output: []byte("boom from container"),
		err:    fakeExitError{code: 2},
	}
	_, err := New("docker", runner).ExecOutput(context.Background(), ExecRequest{
		ContainerID: strings.Repeat("d", 64),
		User:        "0",
		WorkingDir:  "/",
		Command:     []string{"bash", "-c", "false"},
	})
	if err == nil {
		t.Fatal("ExecOutput() error = nil, want failure")
	}
	if !strings.Contains(err.Error(), "exec in managed Sysbox container") || !strings.Contains(err.Error(), "boom from container") {
		t.Fatalf("ExecOutput() error = %q, want action and container output", err)
	}
	if ExitCode(err) != 2 {
		t.Fatalf("ExitCode() = %d, want 2", ExitCode(err))
	}
}
