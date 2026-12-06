package launcher

import (
	"reflect"
	"testing"
)

func TestClineCommand(t *testing.T) {
	t.Parallel()
	got := ClineCommand([]string{"--plan"}, []string{"--model", "devstral"})
	want := []string{"/opt/agents-safe/cline/bin/cline", "--plan", "--model", "devstral"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ClineCommand() = %#v, want %#v", got, want)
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
