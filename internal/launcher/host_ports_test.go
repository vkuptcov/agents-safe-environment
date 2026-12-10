package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/hostmcp"
	"github.com/vkuptcov/agents-safe-environment/internal/launcher/projectenv"
)

const hostPortsWarningPrefix = "warning: built-in host port ollama (localhost:11434) is not forwarded: "

func builtinHostPorts() []projectenv.HostPort {
	return []projectenv.HostPort{{Name: projectenv.BuiltinHostPortName, Port: projectenv.BuiltinHostPort}}
}

// portsAttempt is an attempt that resolves ports against a private runtime directory, so a channel can be
// allocated. It records stderr for the warning assertions.
func portsAttempt(
	t *testing.T, codexConfig string, ports []projectenv.HostPort, builtin bool,
) (*launchAttempt, *strings.Builder) {
	t.Helper()
	return portsAttemptOn(t, &fakeCommandRunner{}, codexConfig, ports, builtin)
}

// portsAttemptOn is portsAttempt with a runner the test inspects afterwards.
func portsAttemptOn(
	t *testing.T, runner *fakeCommandRunner, codexConfig string, ports []projectenv.HostPort, builtin bool,
) (*launchAttempt, *strings.Builder) {
	t.Helper()
	docker := testDocker(runner)
	// A short directory: the long test names t.TempDir embeds would push the control socket path over the
	// platform limit and make every channel unavailable.
	runtimeDir, err := os.MkdirTemp("", "as")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(runtimeDir) })
	docker.LookupEnv = runtimeDirLookup(runtimeDir)
	stderr := new(strings.Builder)
	docker.Stderr = stderr
	return &launchAttempt{
		docker:           docker,
		plan:             testPlanWithHostMCP(writeCodexHome(t, codexConfig)),
		projectKey:       "key",
		hostPorts:        ports,
		hostPortsBuiltin: builtin,
	}, stderr
}

// noRuntimeDir is a host environment without XDG_RUNTIME_DIR, so no channel can be allocated.
func noRuntimeDir(string) (string, bool) { return "", false }

const noChannelWarning = "warning: no host port channel is available; this session cannot forward ports added later"

const codexOllamaLiteral = `
[mcp_servers.models]
url = "http://127.0.0.1:11434/mcp"
`

func TestDefaultPortForwardsWithoutMCP(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, "", builtinHostPorts(), true)
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if got := attempt.hostMCP.set.Label(); got != "localhost:11434" || stderr.Len() != 0 {
		t.Fatalf("set = %q, stderr = %q; want localhost:11434 and no warning", got, stderr.String())
	}
	request, err := attempt.docker.buildCreateRequest(
		attempt.plan, "image", "agents-safe-aba8b4ca4ff345d5d0443c0c",
		hostMCPPlan{
			set: attempt.hostMCP.set, channel: testChannel(t), cold: &coldDecision{withChannel: true}, candidate: true,
		},
		"fingerprint", false,
	)
	if err != nil {
		t.Fatal(err)
	}
	var environment string
	for _, variable := range request.Environment {
		if variable.Key == hostMCPEnv {
			environment = variable.Value
		}
	}
	if environment != hostmcp.SessionTarget {
		t.Fatalf("%s = %q, want the container channel directory", hostMCPEnv, environment)
	}
	if !containsKeyValue(request.Labels, hostMCPLabel+"=localhost:11434") {
		t.Fatalf("labels = %#v, want the host-mcp label to record the port", request.Labels)
	}
}

func TestBuiltinPortCollidingWithMCPEndpointIsOmittedWithWarning(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, codexOllamaLiteral, builtinHostPorts(), true)
	if err := attempt.planHostMCP(); err != nil {
		t.Fatalf("planHostMCP() error = %v, want the built-in port omitted", err)
	}
	if err := attempt.decideColdChannel(); err != nil {
		t.Fatal(err)
	}
	if got := attempt.hostMCP.set.Label(); got != "127.0.0.1:11434" {
		t.Fatalf("set = %q, want only the MCP endpoint", got)
	}
	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], hostPortsWarningPrefix) ||
		!strings.Contains(lines[0], "both need container listener") {
		t.Fatalf("stderr = %q, want one warning naming the port and the collision", stderr.String())
	}
}

func TestExplicitPortCollidingWithMCPEndpointFails(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, codexOllamaLiteral,
		[]projectenv.HostPort{{Name: "ollama", Port: 11434}}, false)
	if err := attempt.planHostMCP(); err != nil {
		t.Fatalf("planHostMCP() error = %v, want the collision deferred to a cold create", err)
	}
	err := attempt.decideColdChannel()
	var collision *hostmcp.CollisionError
	if !errors.As(err, &collision) {
		t.Fatalf("decideColdChannel() error = %v, want a collision", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want no warning", stderr.String())
	}
}

func TestBuiltinPortWithoutChannelWarnsAndForwardsNothing(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, "", builtinHostPorts(), true)
	attempt.docker.LookupEnv = noRuntimeDir
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if err := attempt.decideColdChannel(); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	if attempt.hostMCP.withChannel() || len(lines) != 2 ||
		!strings.HasPrefix(lines[0], hostPortsWarningPrefix+"XDG_RUNTIME_DIR is not set") ||
		lines[1] != noChannelWarning {
		t.Fatalf("withChannel = %v, stderr = %q; want no channel and both warnings",
			attempt.hostMCP.withChannel(), stderr.String())
	}
}

func TestColdCreateExplicitPortWithoutChannelFails(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, "", []projectenv.HostPort{{Name: "ollama", Port: 11434}}, false)
	attempt.docker.LookupEnv = noRuntimeDir
	if err := attempt.planHostMCP(); err != nil {
		t.Fatalf("planHostMCP() error = %v, want the failure at the cold decision", err)
	}
	err := attempt.decideColdChannel()
	if err == nil || !strings.Contains(err.Error(), "--no-host-ports") || stderr.Len() != 0 {
		t.Fatalf("decide error = %v, stderr = %q; want a failure naming --no-host-ports", err, stderr.String())
	}
}

func TestEmptyExplicitSectionWithoutChannelWarnsItCannotGrow(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, "", []projectenv.HostPort{}, false)
	attempt.docker.LookupEnv = noRuntimeDir
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if err := attempt.decideColdChannel(); err != nil {
		t.Fatal(err)
	}
	if err := attempt.allocateHostMCPCandidate(false); err != nil {
		t.Fatal(err)
	}
	if attempt.hostMCP.withChannel() || attempt.hostMCP.candidate ||
		strings.TrimSpace(stderr.String()) != noChannelWarning {
		t.Fatalf("plan = %#v, stderr = %q; want no channel and only the cannot-grow warning",
			attempt.hostMCP, stderr.String())
	}
}

// A discovered MCP endpoint on localhost:11434 shares the endpoint with the built-in port, so the set is not
// empty and a missing channel is not a built-in-only problem: the launch fails where it fails today.
func TestBuiltinPortSharingMCPEndpointWithoutChannelFails(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, `
[mcp_servers.models]
url = "http://localhost:11434/mcp"
`, builtinHostPorts(), true)
	attempt.docker.LookupEnv = noRuntimeDir
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 || attempt.hostMCP.set.Empty() {
		t.Fatalf("set = %q, stderr = %q; want the shared endpoint and no warning", attempt.hostMCP.set.Label(), stderr.String())
	}
	if err := attempt.decideColdChannel(); err == nil || !strings.Contains(err.Error(), "--no-host-ports") {
		t.Fatalf("decide error = %v, want a failure naming --no-host-ports", err)
	}
}

func TestNoHostPortsReadsNoProductFileAndForwardsNothing(t *testing.T) {
	t.Parallel()
	runner := &fakeCommandRunner{}
	attempt, stderr := portsAttemptOn(t, runner, "this is not valid TOML [[[", builtinHostPorts(), true)
	attempt.noHostPorts = true
	if err := attempt.planHostMCP(); err != nil {
		t.Fatalf("--no-host-ports must skip product configuration, got %v", err)
	}
	if err := attempt.allocateHostMCPCandidate(false); err != nil {
		t.Fatal(err)
	}
	request, err := attempt.docker.buildCreateRequest(
		attempt.plan, "image", "agents-safe-aba8b4ca4ff345d5d0443c0c", attempt.hostMCP, "fingerprint", false,
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, variable := range request.Environment {
		if variable.Key == hostMCPEnv {
			t.Fatalf("%s is set, want none", hostMCPEnv)
		}
	}
	for _, mount := range request.Mounts {
		if mount.Target == hostmcp.SessionTarget {
			t.Fatal("want no channel mount")
		}
	}
	if !attempt.hostMCP.set.Empty() || attempt.hostMCP.candidate || len(runner.combinedCalls) != 0 || stderr.Len() != 0 {
		t.Fatalf("plan = %#v, calls = %v, stderr = %q; want nothing", attempt.hostMCP, runner.combinedCalls, stderr.String())
	}
}

func TestOmittedChannelRoleForwardsNothingSilently(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, "this is not valid TOML [[[", builtinHostPorts(), true)
	attempt.plan.HostMCPChannel = false
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if !attempt.hostMCP.set.Empty() || stderr.Len() != 0 {
		t.Fatalf("set = %q, stderr = %q; want an empty set and no extra warning", attempt.hostMCP.set.Label(), stderr.String())
	}
}

func TestEmptyLaunchJoinsEmptySessionWithoutInspectingRelay(t *testing.T) {
	t.Parallel()
	runner := &fakeCommandRunner{}
	attempt := attemptWith(runner)
	attempt.launchFingerprint = "same"
	inspection := runningInspectionWith("same")
	inspection.Config.Labels[hostMCPLabel] = hostmcp.AbsentLabel
	if err := attempt.validateRunningFingerprint(inspection); err != nil {
		t.Fatal(err)
	}
	if err := attempt.reuseHostMCP(context.Background(), inspection); err != nil {
		t.Fatal(err)
	}
	if err := attempt.reuseHostMCPAfterWait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(runner.combinedCalls) != 0 {
		t.Fatalf("calls = %v, want no Docker call", runner.combinedCalls)
	}
}

func TestBannerNamesEveryEndpoint(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, `
[mcp_servers.models]
url = "http://localhost:11434/mcp"
`, builtinHostPorts(), true)
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	attempt.printForwardedEndpoints(attempt.hostMCP.set)
	want := "Forwarding host endpoints: codex:models, host_ports:ollama -> localhost:11434\n"
	if stderr.String() != want {
		t.Fatalf("banner = %q, want %q", stderr.String(), want)
	}
}

func runningInspectionWith(fingerprint string) dockercli.ContainerInspection {
	inspection := dockercli.ContainerInspection{ID: strings.Repeat("a", 64)}
	inspection.State.Running = true
	inspection.Config.Labels = map[string]string{launchConfigLabel: fingerprint}
	return inspection
}

func TestBuiltinPortCollidingWithExpandedIPv6EndpointIsOmittedWithWarning(t *testing.T) {
	t.Parallel()
	attempt, stderr := portsAttempt(t, `
[mcp_servers.models]
url = "http://[0:0:0:0:0:0:0:1]:11434/mcp"
`, builtinHostPorts(), true)
	if err := attempt.planHostMCP(); err != nil {
		t.Fatalf("planHostMCP() error = %v, want the built-in port omitted", err)
	}
	if err := attempt.decideColdChannel(); err != nil {
		t.Fatal(err)
	}
	if got := attempt.hostMCP.set.Label(); got != "[0:0:0:0:0:0:0:1]:11434" {
		t.Fatalf("set = %q, want only the MCP endpoint as configured", got)
	}
	if !strings.HasPrefix(stderr.String(), hostPortsWarningPrefix) ||
		!strings.Contains(stderr.String(), "both need container listener [::1]:11434") {
		t.Fatalf("stderr = %q, want one warning naming the contested listener", stderr.String())
	}
}

// A cold create pins one image for the sidecar and the session, and that image must speak channel
// protocol 2: an older image would accept the first list and silently ignore every growth.
func TestColdCreateRejectsImageWithoutChannelProtocol(t *testing.T) {
	t.Parallel()
	imageID := "sha256:" + strings.Repeat("a", 64)
	for name, labels := range map[string]map[string]string{
		"nolabel": nil,
		"older":   {channelProtocolLabel: "1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inspection := dockercli.ImageInspection{ID: imageID}
			inspection.Config.Labels = labels
			runner := &fakeCommandRunner{outputs: []commandResult{
				{output: encodeImageInspection(t, inspection)},
			}}
			attempt := imagePinAttempt(t, runner)
			attempt.image = "old:image"
			if err := attempt.planHostMCP(); err != nil {
				t.Fatal(err)
			}
			if err := attempt.decideColdChannel(); err != nil {
				t.Fatal(err)
			}
			err := attempt.resolveHostMCPImage(context.Background())
			want := `image "old:image" does not declare agents-safe.channel-protocol 2; rebuild it (make docker-build)`
			if err == nil || err.Error() != want {
				t.Fatalf("resolveHostMCPImage() error = %v, want %q", err, want)
			}
			if attempt.hostMCPImageID != "" {
				t.Fatalf("hostMCPImageID = %q, want none pinned", attempt.hostMCPImageID)
			}
		})
	}
}

func TestColdCreatePinsImageWithChannelProtocol(t *testing.T) {
	t.Parallel()
	imageID := "sha256:" + strings.Repeat("a", 64)
	inspection := dockercli.ImageInspection{ID: imageID}
	inspection.Config.Labels = map[string]string{channelProtocolLabel: channelProtocolVersion}
	runner := &fakeCommandRunner{outputs: []commandResult{
		{output: encodeImageInspection(t, inspection)},
	}}
	attempt := imagePinAttempt(t, runner)
	attempt.image = "new:image"
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if err := attempt.decideColdChannel(); err != nil {
		t.Fatal(err)
	}
	if err := attempt.resolveHostMCPImage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if attempt.hostMCPImageID != imageID {
		t.Fatalf("hostMCPImageID = %q, want %q", attempt.hostMCPImageID, imageID)
	}
}

func encodeImageInspection(t *testing.T, inspection dockercli.ImageInspection) []byte {
	t.Helper()
	data, err := json.Marshal([]dockercli.ImageInspection{inspection})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// imagePinAttempt is portsAttemptOn with a short runtime directory, because the long test names that
// t.TempDir embeds would push the control socket path over the platform limit and drop the built-in port.
func imagePinAttempt(t *testing.T, runner *fakeCommandRunner) *launchAttempt {
	t.Helper()
	attempt, _ := portsAttemptOn(t, runner, "", builtinHostPorts(), true)
	runtimeDir, err := os.MkdirTemp("", "as")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(runtimeDir) })
	attempt.docker.LookupEnv = runtimeDirLookup(runtimeDir)
	attempt.cli = dockercli.New("docker", runner)
	return attempt
}

// A join adopts the running session's image ID. A cold retry that then decides on no channel creates a new
// session from the image prepareImage selected, not from the previous session's pin.
func TestColdCreateWithoutChannelIgnoresJoinAdoptedImage(t *testing.T) {
	t.Parallel()
	adopted := "sha256:" + strings.Repeat("a", 64)
	runner := &fakeCommandRunner{outputs: []commandResult{dockerAnswers}}
	attempt := imagePinAttempt(t, runner)
	attempt.docker.LookupEnv = noRuntimeDir
	attempt.image = "prepared:b"
	attempt.containerName = growthSessionID
	attempt.hostMCPImageID = adopted
	if err := attempt.planHostMCP(); err != nil {
		t.Fatal(err)
	}
	if err := attempt.decideColdChannel(); err != nil {
		t.Fatal(err)
	}
	if attempt.hostMCP.withChannel() {
		t.Fatal("no runtime directory must leave the cold create without a channel")
	}
	if err := attempt.resolveHostMCPImage(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := attempt.createContainer(context.Background(), testSessionName); err != nil {
		t.Fatal(err)
	}
	create := runner.combinedCalls[len(runner.combinedCalls)-1]
	if !slices.Contains(create, "prepared:b") || slices.Contains(create, adopted) {
		t.Fatalf("create = %v, want the prepared image and not the adopted ID", create)
	}
}
