package launcher

import (
	"context"
	"io"
	"reflect"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
)

func TestClineCommand(t *testing.T) {
	t.Parallel()
	got := ClineCommand([]string{"--plan"}, []string{"--model", "devstral"})
	want := []string{"/opt/agents-safe/cline/bin/cline", "--plan", "--model", "devstral"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ClineCommand() = %#v, want %#v", got, want)
	}
}

func TestUpdateClineRunsIsolatedMaintenanceContainer(t *testing.T) {
	t.Parallel()
	runner := &fakeCommandRunner{}
	err := updateCline(context.Background(), dockercli.New("docker", runner), "agents-safe-mvp:local", io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("updateCline() error = %v", err)
	}
	want := []string{
		"docker", "run", "--rm",
		"--mount", "type=volume,source=agents-safe-cline,target=/opt/agents-safe/cline",
		"--entrypoint", clineUpdateEntrypoint,
		"agents-safe-mvp:local",
	}
	if !reflect.DeepEqual(runner.runCalls, [][]string{want}) {
		t.Fatalf("run calls = %#v, want %#v", runner.runCalls, [][]string{want})
	}
}

func TestUpdateClinePreservesContainerExitCode(t *testing.T) {
	t.Parallel()
	runner := &fakeCommandRunner{runErrors: []error{fakeExitError{code: 23}}}
	err := updateCline(context.Background(), dockercli.New("docker", runner), "agents-safe-mvp:local", io.Discard, io.Discard)
	if err == nil || dockercli.ExitCode(err) != 23 {
		t.Fatalf("updateCline() error = %v, exit = %d", err, dockercli.ExitCode(err))
	}
}

func TestExecSetsClineHubAndDatabasePaths(t *testing.T) {
	t.Parallel()
	plan := testPlan()
	request, err := hostLauncher(1000, 1000, "/home/developer", "").buildExecRequest(plan, []string{"cline"}, "container")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"CLINE_HUB_DISCOVERY_PATH=/home/developer/.local/state/agents-safe/cline-hub/production.json",
		"CLINE_DB_DATA_DIR=/home/developer/.cline/data/agents-safe/" + ProjectKey(1000, plan.ProjectRoot) + "/db",
	} {
		if !containsKeyValue(request.Environment, want) {
			t.Errorf("environment = %#v, want %s", request.Environment, want)
		}
	}
}
