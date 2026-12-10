package launcher

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
)

const nestedMarker = "#agents-safe-nested\n"

func TestParseSessionServices(t *testing.T) {
	webInspect := `{"Name":"/web-1","NetworkSettings":{"Ports":{` +
		`"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8080"}],"9000/tcp":null,` +
		`"5353/udp":[{"HostIp":"","HostPort":"5300"},{"HostIp":"::","HostPort":""}]}}}` + "\n" +
		`{"Name":"/web-2","NetworkSettings":{"Ports":{"80/tcp":[{"HostIp":"127.0.0.2","HostPort":"9090"}]}}}` + "\n"
	tests := []struct {
		name   string
		output string
		want   []SessionService
	}{
		{"loopback kept", "tcp LISTEN 0 4096 127.0.0.1:11434 0.0.0.0:* users:((\"ollama\",pid=1,fd=7))\n",
			[]SessionService{{Protocol: "tcp", Port: 11434, Owner: "ollama"}}},
		{"wildcards kept", "tcp LISTEN 0 1 0.0.0.0:81 0.0.0.0:* users:((\"a\",pid=1,fd=1))\n" +
			"tcp LISTEN 0 1 *:82 *:* users:((\"b\",pid=1,fd=1))\n" +
			"tcp LISTEN 0 1 [::]:83 [::]:* users:((\"c\",pid=1,fd=1))\n",
			[]SessionService{
				{Protocol: "tcp", Port: 81, Owner: "a"},
				{Protocol: "tcp", Port: 82, Owner: "b"},
				{Protocol: "tcp", Port: 83, Owner: "c"},
			}},
		{"other addresses dropped", "tcp LISTEN 0 1 [::1]:47831 [::]:* users:((\"a\",pid=1,fd=1))\n" +
			"tcp LISTEN 0 1 10.0.0.2:22 0.0.0.0:* users:((\"b\",pid=1,fd=1))\n" +
			"udp UNCONN 0 0 127.0.0.53%lo:53 0.0.0.0:* users:((\"c\",pid=1,fd=1))\n", nil},
		{"supervisor dropped", "tcp LISTEN 0 1 127.0.0.1:11434 0.0.0.0:* users:((\"agents-safe-ses\",pid=84,fd=7))\n", nil},
		{"supervisor row does not hide a service", "tcp LISTEN 0 1 127.0.0.1:80 0.0.0.0:* users:((\"agents-safe-ses\",pid=84,fd=7))\n" +
			"tcp LISTEN 0 1 0.0.0.0:80 0.0.0.0:* users:((\"nginx\",pid=9,fd=7))\n",
			[]SessionService{{Protocol: "tcp", Port: 80, Owner: "nginx"}}},
		{"no process column", "tcp LISTEN 0 511 [::]:8000 [::]:*\n",
			[]SessionService{{Protocol: "tcp", Port: 8000}}},
		{"udp kept", "udp UNCONN 0 0 0.0.0.0:5353 0.0.0.0:* users:((\"x\",pid=1,fd=3))\n",
			[]SessionService{{Protocol: "udp", Port: 5353, Owner: "x"}}},
		{"tcp and udp on one port", "udp UNCONN 0 0 0.0.0.0:53 0.0.0.0:* users:((\"d\",pid=1,fd=3))\n" +
			"tcp LISTEN 0 1 0.0.0.0:53 0.0.0.0:* users:((\"d\",pid=1,fd=4))\n",
			[]SessionService{{Protocol: "tcp", Port: 53, Owner: "d"}, {Protocol: "udp", Port: 53, Owner: "d"}}},
		{"duplicate family sockets first row wins, sorted by port",
			"tcp LISTEN 0 1 0.0.0.0:9000 0.0.0.0:* users:((\"a\",pid=1,fd=3))\n" +
				"tcp LISTEN 0 1 0.0.0.0:100 0.0.0.0:* users:((\"b\",pid=1,fd=3))\n" +
				"tcp LISTEN 0 1 [::]:9000 [::]:* users:((\"c\",pid=1,fd=3))\n",
			[]SessionService{{Protocol: "tcp", Port: 100, Owner: "b"}, {Protocol: "tcp", Port: 9000, Owner: "a"}}},
		{"nested publisher replaces proxy owner",
			"tcp LISTEN 0 1 0.0.0.0:8080 0.0.0.0:* users:((\"docker-proxy\",pid=1,fd=4))\n" +
				"tcp LISTEN 0 1 [::]:8080 [::]:* users:((\"docker-proxy\",pid=1,fd=4))\n" +
				"udp UNCONN 0 0 0.0.0.0:5300 0.0.0.0:* users:((\"docker-proxy\",pid=2,fd=4))\n" +
				"tcp LISTEN 0 1 0.0.0.0:80 0.0.0.0:* users:((\"nginx\",pid=3,fd=4))\n" + nestedMarker + webInspect,
			[]SessionService{
				{Protocol: "tcp", Port: 80, Owner: "nginx"},
				{Protocol: "udp", Port: 5300, Owner: "web-1", Nested: true},
				{Protocol: "tcp", Port: 8080, Owner: "web-1", Nested: true},
			}},
		{"v6only socket dropped, dual-stack kept",
			"tcp LISTEN 0 511 [::]:18095 [::]:* users:((\"node\",pid=1,fd=18)) uid:1000 ino:1 sk:4001 cgroup:/init.scope v6only:1 <->\n" +
				"tcp LISTEN 0 511 *:18096 *:* users:((\"node\",pid=2,fd=18)) uid:1000 ino:2 sk:3002 cgroup:/init.scope v6only:0 <->\n",
			[]SessionService{{Protocol: "tcp", Port: 18096, Owner: "node"}}},
		{"nested publisher on unreachable address does not relabel",
			"tcp LISTEN 0 1 0.0.0.0:9090 0.0.0.0:* users:((\"docker-proxy\",pid=1,fd=4))\n" + nestedMarker + webInspect,
			[]SessionService{{Protocol: "tcp", Port: 9090, Owner: "docker-proxy"}}},
		{"non-proxy owner of a published port keeps its name",
			"tcp LISTEN 0 1 127.0.0.1:8080 0.0.0.0:* users:((\"nginx\",pid=1,fd=4))\n" + nestedMarker + webInspect,
			[]SessionService{{Protocol: "tcp", Port: 8080, Owner: "nginx"}}},
		{"owner control characters replaced",
			"tcp LISTEN 0 1 0.0.0.0:80 0.0.0.0:* users:((\"\x1b[31m\",pid=1,fd=4))\n",
			[]SessionService{{Protocol: "tcp", Port: 80, Owner: "?[31m"}}},
		{"empty nested section", "tcp LISTEN 0 1 0.0.0.0:80 0.0.0.0:* users:((\"a\",pid=1,fd=3))\n" + nestedMarker,
			[]SessionService{{Protocol: "tcp", Port: 80, Owner: "a"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			output := test.output
			if !strings.Contains(output, nestedMarker) {
				output += nestedMarker
			}
			got, err := parseSessionServices([]byte(output))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("services = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestParseSessionServicesRejectsBadOutput(t *testing.T) {
	tests := map[string]string{
		"missing marker":    "tcp LISTEN 0 1 0.0.0.0:80 0.0.0.0:*\n",
		"short line":        "tcp LISTEN 0\n" + nestedMarker,
		"bad port":          "tcp LISTEN 0 1 0.0.0.0:http 0.0.0.0:*\n" + nestedMarker,
		"no port separator": "tcp LISTEN 0 1 localhost 0.0.0.0:*\n" + nestedMarker,
		"unknown protocol":  "sctp LISTEN 0 1 0.0.0.0:80 0.0.0.0:*\n" + nestedMarker,
		"bad nested json":   nestedMarker + "not json",
		"nested array":      nestedMarker + "[{}]",
	}
	for name, output := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := parseSessionServices([]byte(output)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func ownedLabels(root string) map[string]string {
	return map[string]string{
		managedLabel:     managedLabelValue,
		projectPathLabel: root,
		hostUIDLabel:     "1000",
	}
}

func showInspection(
	t *testing.T, running bool, status string, networks map[string]string, labels map[string]string,
) string {
	t.Helper()
	record := map[string]any{
		"Id":     strings.Repeat("a", 64),
		"Name":   "/" + testSessionName,
		"State":  map[string]any{"Running": running, "Status": status},
		"Config": map[string]any{"Labels": labels},
	}
	endpoints := map[string]any{}
	for name, address := range networks {
		endpoints[name] = map[string]any{"IPAddress": address}
	}
	record["NetworkSettings"] = map[string]any{"Networks": endpoints}
	encoded, err := json.Marshal([]any{record})
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func inspected(output string) commandResult { return commandResult{output: []byte(output)} }

func TestShowSession(t *testing.T) {
	const root = "/work/project"
	bridge := map[string]string{"bridge": "172.17.0.2"}
	ssOutput := "tcp LISTEN 0 1 127.0.0.1:3000 0.0.0.0:* users:((\"node\",pid=1,fd=3))\n" + nestedMarker
	tests := []struct {
		name    string
		results []commandResult
		want    SessionReport
		wantErr string
		execed  bool
	}{
		{"absent", []commandResult{containerNotFound()},
			SessionReport{Container: "-", State: "absent"}, "", false},
		{"exited", []commandResult{inspected(showInspection(t, false, "exited", nil, ownedLabels(root)))},
			SessionReport{Container: testSessionName, State: "exited"}, "", false},
		{"paused is not listed", []commandResult{inspected(showInspection(t, true, "paused", bridge, ownedLabels(root)))},
			SessionReport{Container: testSessionName, State: "paused"}, "", false},
		{"running without bridge address",
			[]commandResult{inspected(showInspection(t, true, "running", map[string]string{"other": "10.1.1.1"}, ownedLabels(root)))},
			SessionReport{}, testSessionName, false},
		{"failed listing escapes control characters", []commandResult{
			inspected(showInspection(t, true, "running", bridge, ownedLabels(root))),
			{output: []byte("bad\x1b[2Jline\nnext"), err: fakeExitError{code: 1}},
		}, SessionReport{}, "bad?[2Jline\nnext", true},
		{"running", []commandResult{
			inspected(showInspection(t, true, "running", bridge, ownedLabels(root))),
			inspected(ssOutput),
		}, SessionReport{
			Container: testSessionName, State: "running", Address: "172.17.0.2",
			Services: []SessionService{{Protocol: "tcp", Port: 3000, Owner: "node"}},
		}, "", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runner := &fakeCommandRunner{outputs: test.results}
			client := dockercli.New("docker", runner)
			got, err := ShowSession(context.Background(), client, 1000, root)
			if (len(runner.combinedCalls) == 2) != test.execed {
				t.Fatalf("calls = %v, want exec %v", runner.combinedCalls, test.execed)
			}
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("report = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestShowSessionExecArguments(t *testing.T) {
	runner := &fakeCommandRunner{outputs: []commandResult{
		inspected(showInspection(t, true, "running", map[string]string{"bridge": "172.17.0.2"}, ownedLabels("/p"))),
		inspected(nestedMarker),
	}}
	if _, err := ShowSession(context.Background(), dockercli.New("docker", runner), 1000, "/p"); err != nil {
		t.Fatal(err)
	}
	want := []string{"docker", "exec", "--user", "0", "--workdir", "/", strings.Repeat("a", 64), "bash", "-c", sessionShowScript}
	if len(runner.combinedCalls) != 2 || !reflect.DeepEqual(runner.combinedCalls[1], want) {
		t.Fatalf("calls = %q, want exec %q", runner.combinedCalls, want)
	}
}

func TestShowSessionDiscoversStoppedSessionByWorktreeLabels(t *testing.T) {
	const root = "/work/feature checkout"
	id := strings.Repeat("a", 64)
	runner := &fakeCommandRunner{
		outputs: []commandResult{inspected(showInspection(t, false, "exited", nil, ownedLabels(root)))},
	}
	report, err := ShowSession(context.Background(), dockercli.New("docker", runner), 1000, root)
	if err != nil || report.Container != testSessionName || report.State != "exited" {
		t.Fatalf("ShowSession() = %+v, %v", report, err)
	}
	wantList := []string{
		"docker", "container", "ls", "--all", "--quiet", "--no-trunc",
		"--filter", "label=agents-safe.managed=true",
		"--filter", "label=agents-safe.project-path=" + root,
		"--filter", "label=agents-safe.host-uid=1000",
	}
	if !reflect.DeepEqual(runner.listCalls, [][]string{wantList}) ||
		!reflect.DeepEqual(runner.combinedCalls, [][]string{{"docker", "container", "inspect", id}}) {
		t.Fatalf("show used list %v and calls %v", runner.listCalls, runner.combinedCalls)
	}
}

func TestShowSessionRejectsMultipleMatchingContainers(t *testing.T) {
	runner := &fakeCommandRunner{listResult: inspected(strings.Repeat("a", 64) + "\n" + strings.Repeat("b", 64))}
	_, err := ShowSession(context.Background(), dockercli.New("docker", runner), 1000, "/work/project")
	if err == nil || !strings.Contains(err.Error(), "multiple agents-safe sessions") || len(runner.combinedCalls) != 0 {
		t.Fatalf("ShowSession() error = %v, calls = %v", err, runner.combinedCalls)
	}
}
