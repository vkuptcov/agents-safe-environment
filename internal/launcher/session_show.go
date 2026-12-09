package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/vkuptcov/agents-safe-environment/internal/launcher/dockercli"
)

// SessionRunningState is the SessionReport.State of a session whose container runs.
const SessionRunningState = "running"

const (
	sessionAbsentState   = "absent"
	sessionBridgeNetwork = "bridge"
	// sessionSupervisorProcess is the in-session supervisor that forwards host endpoints
	// into the session; its sockets are not session services. ss truncates names to 15 bytes.
	sessionSupervisorProcess = "agents-safe-ses"
	sessionNestedMarker      = "#agents-safe-nested"
)

// sessionShowScript prints ss output, a marker line, then one JSON object per running nested
// container, limited to its name and port bindings so no nested configuration leaves the session.
// One exec keeps the command to a single read-only round trip; a failing ss is fatal, while a missing
// or failing nested Docker only means there are no nested containers to label. -e adds the v6only flag;
// ss warnings stay out of the listing, since the exec merges stderr into the parsed output.
const sessionShowScript = `ss -H -l -t -u -n -p -e 2>/dev/null || { echo 'ss could not list session sockets' >&2; exit 1; }
echo '` + sessionNestedMarker + `'
ids=$(docker ps -q 2>/dev/null) || exit 0
if [ -n "$ids" ]; then docker inspect --format '{"Name":{{json .Name}},"NetworkSettings":{"Ports":{{json .NetworkSettings.Ports}}}}' $ids 2>/dev/null || true; fi
`

// SessionService is one host-reachable listening socket in a session. Nested is true when Owner
// names a nested container that publishes the port instead of a process.
type SessionService struct {
	Protocol string
	Port     int
	Owner    string
	Nested   bool
}

// SessionReport is the state of one worktree's session. Address and Services are set only while
// the session runs.
type SessionReport struct {
	Container string
	State     string
	Address   string
	Services  []SessionService
}

// ShowSession reads the session's state and, while it runs, its bridge address and services. It
// never creates or starts a session, and its exec does not register with the session manager.
func ShowSession(
	ctx context.Context,
	client *dockercli.Client,
	hostUID int,
	projectRoot string,
) (SessionReport, error) {
	name := ProjectContainerName(hostUID, projectRoot)
	inspection, found, err := client.Inspect(ctx, name)
	if err != nil {
		return SessionReport{}, err
	}
	if !found {
		return SessionReport{Container: name, State: sessionAbsentState}, nil
	}
	if err := validateSessionLabels(inspection, hostUID, projectRoot); err != nil {
		return SessionReport{}, err
	}
	if inspection.State.Status != SessionRunningState {
		return SessionReport{Container: name, State: inspection.State.Status}, nil
	}
	address := inspection.NetworkSettings.Networks[sessionBridgeNetwork].IPAddress
	if address == "" {
		return SessionReport{}, fmt.Errorf("session container %q has no %s network address", name, sessionBridgeNetwork)
	}
	output, err := client.ExecOutput(ctx, dockercli.ExecRequest{
		ContainerID: inspection.ID,
		User:        "0",
		WorkingDir:  "/",
		Command:     []string{"bash", "-c", sessionShowScript},
	})
	if err != nil {
		// The diagnostic carries output written inside the sandbox; it reaches the host terminal.
		return SessionReport{}, fmt.Errorf("list services of session %q: %s", name, printableDiagnostic(err.Error()))
	}
	services, err := parseSessionServices(output)
	if err != nil {
		return SessionReport{}, fmt.Errorf("list services of session %q: %w", name, err)
	}
	return SessionReport{Container: name, State: SessionRunningState, Address: address, Services: services}, nil
}

// reachableSessionHosts are the only local addresses the session's loopback translation can
// reach; a socket bound elsewhere (including [::1] and scoped addresses) is not a service.
var reachableSessionHosts = []string{"127.0.0.1", "0.0.0.0", "*", "[::]"}

// publishedHostIPs are the host addresses of a nested port binding that the session's own
// sockets can answer for; a binding on any other address is not the owner of a session socket.
var publishedHostIPs = []string{"", "0.0.0.0", "127.0.0.1", "::"}

// sessionNestedProxy is the process that holds a nested container's published port in the session.
const sessionNestedProxy = "docker-proxy"

type sessionPortKey struct {
	protocol string
	port     int
}

// parseSessionServices turns sessionShowScript output into sorted, de-duplicated services.
func parseSessionServices(output []byte) ([]SessionService, error) {
	socketsText, nestedText, found := strings.Cut(string(output), sessionNestedMarker+"\n")
	if !found {
		return nil, errors.New("service listing is missing the nested-container section")
	}
	published, err := parseNestedPublishers(nestedText)
	if err != nil {
		return nil, err
	}
	var services []SessionService
	seen := map[sessionPortKey]bool{}
	for line := range strings.SplitSeq(socketsText, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 5 || (fields[0] != "tcp" && fields[0] != "udp") {
			return nil, fmt.Errorf("unexpected socket line %q", line)
		}
		host, portText, ok := cutLast(fields[4], ":")
		port, portErr := strconv.Atoi(portText)
		if !ok || portErr != nil {
			return nil, fmt.Errorf("unexpected socket address in line %q", line)
		}
		owner := socketOwner(line)
		key := sessionPortKey{protocol: fields[0], port: port}
		// v6only sockets accept no IPv4, so the IPv4 translation cannot reach them.
		if !slices.Contains(reachableSessionHosts, host) || slices.Contains(fields, "v6only:1") ||
			owner == sessionSupervisorProcess || seen[key] {
			continue
		}
		seen[key] = true
		service := SessionService{Protocol: key.protocol, Port: port, Owner: owner}
		if nested, ok := published[key]; ok && owner == sessionNestedProxy {
			service.Owner, service.Nested = nested, true
		}
		service.Owner = printableOwner(service.Owner)
		services = append(services, service)
	}
	slices.SortFunc(services, func(a, b SessionService) int {
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return strings.Compare(a.Protocol, b.Protocol)
	})
	return services, nil
}

// printableOwner replaces non-printable runes: names come from inside the sandbox and reach the
// host terminal.
func printableOwner(owner string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, owner)
}

// printableDiagnostic is printableOwner for multi-line text: line breaks and tabs survive.
func printableDiagnostic(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, text)
}

func cutLast(value, separator string) (before, after string, found bool) {
	index := strings.LastIndex(value, separator)
	if index < 0 {
		return value, "", false
	}
	return value[:index], value[index+len(separator):], true
}

// socketOwner returns the first process name of an ss line, or "" when ss printed none.
func socketOwner(line string) string {
	_, rest, found := strings.Cut(line, `(("`)
	if !found {
		return ""
	}
	name, _, _ := strings.Cut(rest, `"`)
	return name
}

// parseNestedPublishers maps each published (protocol, port) to the nested container publishing
// it. The section is one JSON object per container. Ports the host side does not bind (null or
// empty bindings) and bindings on addresses the session cannot answer for are skipped.
func parseNestedPublishers(text string) (map[sessionPortKey]string, error) {
	published := map[sessionPortKey]string{}
	decoder := json.NewDecoder(strings.NewReader(text))
	for {
		var container struct {
			Name            string `json:"Name"`
			NetworkSettings struct {
				Ports map[string][]struct {
					HostIP   string `json:"HostIp"`
					HostPort string `json:"HostPort"`
				} `json:"Ports"`
			} `json:"NetworkSettings"`
		}
		if err := decoder.Decode(&container); errors.Is(err, io.EOF) {
			return published, nil
		} else if err != nil {
			return nil, fmt.Errorf("parse nested container inspection: %w", err)
		}
		name := strings.Trim(container.Name, "/")
		for spec, bindings := range container.NetworkSettings.Ports {
			_, protocol, _ := cutLast(spec, "/")
			for _, binding := range bindings {
				if binding.HostPort == "" || !slices.Contains(publishedHostIPs, binding.HostIP) {
					continue
				}
				port, err := strconv.Atoi(binding.HostPort)
				if err != nil {
					return nil, fmt.Errorf("nested container %q publishes invalid port %q", name, binding.HostPort)
				}
				key := sessionPortKey{protocol: protocol, port: port}
				if _, taken := published[key]; !taken {
					published[key] = name
				}
			}
		}
	}
}

// validateSessionLabels refuses a container that has the deterministic name but is not this
// worktree's agents-safe session, so show never execs into a foreign container.
func validateSessionLabels(inspection dockercli.ContainerInspection, hostUID int, projectRoot string) error {
	expected := slices.Concat(
		[]dockercli.KeyValue{{Key: managedLabel, Value: managedLabelValue}},
		(&DockerLauncher{HostUID: hostUID}).ownershipLabels(projectRoot),
	)
	for _, label := range expected {
		if got := inspection.Config.Labels[label.Key]; got != label.Value {
			return fmt.Errorf(
				"container %q is not this worktree's agents-safe session: label %s=%q, expected %q",
				ProjectContainerName(hostUID, projectRoot), label.Key, got, label.Value,
			)
		}
	}
	return nil
}
