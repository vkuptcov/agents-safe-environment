# Session Show and UDP Service Access

Status: completed
Created: 2026-12-09
Design: [Host Access to Session Services](../../design-docs/session-service-access.md)
Scope:
- `internal/container/service_access.go`: UDP translation rules.
- `internal/launcher/dockercli/`: bridge address in inspection, captured exec output.
- `internal/launcher/session_show.go`: session report and `ss`/nested-Docker parsing.
- `cmd/agents-safe/`: the `show` subcommand.
- `tests/smoke/sysbox_service_access_test.go`: real UDP and `show` proof.
- Docs: `README.md`, the design doc status, this plan and the plan index.

## Objective

A developer runs `agents-safe show` in a worktree and sees the session's bridge IP and every TCP and UDP service
reachable from the host, without `docker ps`/`docker inspect`. UDP services become reachable the same way TCP ones
already are.

## Done Criteria

- The supervisor installs a TCP and a UDP pair of NAT rules after the unchanged filter guard.
- `agents-safe show` prints the report described in contract section 4 of the design doc.
- `agents-safe -- show` still runs a container command named `show`.
- `make test`, `make lint`, and `make check-docs` pass.
- `make test-smoke-go` passes on a Sysbox host (cannot run inside an agents-safe session; reported as a blocker
  there).

## Current Baseline

- `configureSessionServiceAccess` installs the guard plus one TCP-only DNAT/SNAT pair.
- `dockercli.ContainerInspection` carries no network settings; `Client.Exec` streams to caller writers only.
- `cmd/agents-safe` dispatches only `init` before handing arguments to `cli.Run`.
- `ss` inside a session reports supervisor sockets with the truncated process name `agents-safe-ses`.

## Implementation Decisions

- UDP rules: append the UDP SNAT and DNAT rules after the TCP pair with identical matches and `-p udp`.
- Container lookup: `ProjectContainerName(os.Getuid(), project.WorktreeRoot)`, the launcher's own derivation.
- One exec: `docker exec --user 0 --workdir / <id> bash -c <script>`; the script prints `ss -H -l -t -u -n -p`, a
  marker line `#agents-safe-nested`, then `docker inspect` of running nested containers (nothing when none).
- Supervisor filter: drop sockets whose first owning process is `agents-safe-ses`; `run` wrappers never listen.
- Reachable local addresses: exactly `127.0.0.1`, `0.0.0.0`, `*`, `[::]`; anything else, including `%dev`
  suffixes and `[::1]`, is dropped.
- Nested labelling: any `(protocol, port)` a running nested container publishes takes `<name> (nested container)`
  as its owner, whatever process holds the socket.
- Dedupe by `(protocol, port)` keeping the first row; sort by port, then protocol.
- Output: no state other than Docker's `State.Status` or `absent`; exit 0 for missing or stopped sessions.

## Phases

### Phase 1: UDP translation

Purpose: Make UDP services reachable through the session IP.
Status: done
Done when: the rule test pins guard, TCP pair, UDP pair in order.

1. Extend `TestServiceAccessInstallsHostScopedRules` in `internal/container/service_access_test.go` with:
   - `iptables -w 2 -t nat -A INPUT -i eth0 -s 172.17.0.1/32 -d 127.0.0.1/32 -p udp -m conntrack --ctstate DNAT -j SNAT --to-source 127.0.0.1`
   - `iptables -w 2 -t nat -A PREROUTING -i eth0 -s 172.17.0.1/32 -m addrtype --dst-type LOCAL -p udp -j DNAT --to-destination 127.0.0.1`
   appended after the two TCP lines, in that order.
2. Generate the per-protocol rules in `configureSessionServiceAccess` (loop over `tcp`, `udp`); update its doc
   comment to say TCP and UDP.
3. Run `go test ./internal/container`.

### Phase 2: Docker CLI support

Purpose: Let host code read the bridge address and capture exec output.
Status: done
Done when: inspection decodes `NetworkSettings.Networks.<name>.IPAddress` and `ExecOutput` returns combined output.

1. Add to `ContainerInspection` in `internal/launcher/dockercli/request.go`:
   `NetworkSettings struct { Networks map[string]struct{ IPAddress string `json:"IPAddress"` } `json:"Networks"` } `json:"NetworkSettings"``.
2. Add `func (client *Client) ExecOutput(ctx context.Context, request ExecRequest) ([]byte, error)` in `exec.go`:
   `BuildExecArgs` + `combinedOutput`; on failure return `commandFailure("exec in managed Sysbox container", output, err)`.
3. Tests in `inspect_test.go` (bridge IP decoded) and `exec_test.go` (argv is
   `exec --user 0 --workdir / <id> bash -c <script>`, output returned, failure wraps output) following those files'
   existing fake-runner style.
4. Run `go test ./internal/launcher/dockercli`.

### Phase 3: Session report

Purpose: Turn inspection plus `ss` and nested-Docker output into the report the CLI prints.
Status: done
Done when: parsing and `ShowSession` tests cover every rule in Implementation Decisions.

1. Create `internal/launcher/session_show.go` with:
   - `type SessionService struct { Protocol string; Port int; Owner string; Nested bool }`
   - `type SessionReport struct { Container string; State string; Address string; Services []SessionService }`
   - `func ShowSession(ctx context.Context, client *dockercli.Client, hostUID int, projectRoot string) (SessionReport, error)`
   - unexported `parseSessionServices(output []byte) ([]SessionService, error)` and the script constant.
2. `ShowSession`: not found → `State: "absent"`; not running → `State: State.Status`; running → `State: "running"`,
   `Address` from the `bridge` network (empty is an error naming the container), services from `ExecOutput`.
3. Parsing: per `ss` line take fields 0 (`tcp`/`udp`), 4 (local `host:port`, split at the last `:`), and the first
   `(("name"` of the process column (empty when absent). Malformed lines and a missing marker are errors.
   Nested JSON: `[]{ Name; NetworkSettings.Ports map["<port>/<proto>"][]{ HostIp, HostPort } }`; trim `/` from
   names; `null` bindings are skipped.
4. Tests in `internal/launcher/session_show_test.go`, table-driven over raw script output:
   - loopback, `0.0.0.0`, `*`, `[::]` kept; `[::1]`, `10.0.0.2`, `127.0.0.53%lo` dropped;
   - `agents-safe-ses` sockets dropped; socket without process column kept with empty owner;
   - `0.0.0.0:8080` plus `[::]:8080` by `docker-proxy` → one row, owner `web-1`, `Nested: true`;
   - UDP row kept; TCP and UDP on one port → two rows, `tcp` first;
   - empty nested section; missing marker → error;
   - `ShowSession` through a fake `dockercli.Runner`: absent, exited, running without bridge IP (error), running.
5. Run `go test ./internal/launcher`.

### Phase 4: `agents-safe show`

Purpose: Expose the report as a command.
Status: done
Done when: `agents-safe show` prints the documented layout and `agents-safe -- show` still execs in the container.

1. In `cmd/agents-safe/main.go`: dispatch `args[0] == "show"` to `runShow`; add
   `showSession func(context.Context, gitproject.Project) (launcher.SessionReport, error)` to
   `commandDependencies`; production calls `launcher.ShowSession` with `dockercli.New("docker",
   dockercli.NewProcessRunner())`, `os.Getuid()`, `project.WorktreeRoot`.
2. `runShow` flags: only `--project` (default `.`); `--help` prints `showUsage` and exits 0; unknown flag or
   positional argument → usage on stderr, exit 2; discovery or report error → `agents-safe show: <err>`, exit 1.
3. Output, rows aligned with `text/tabwriter` (padding 2):
   - always `Session:  <container>  <state>`;
   - when running, then `Address:  <ip>`, a blank line, and either `Services:` with rows
     `  <proto>  <ip>:<port>  <owner>` (nested owner `<name> (nested container)`, empty owner `-`) or
     `Services: none`.
4. Add `show` to `usage` and a sentence: `Use agents-safe -- show to execute a container command named show.`
5. Tests in `cmd/agents-safe/main_test.go`: absent, running with services, running without services, `--help`,
   positional argument rejected, error path, and `-- show` reaching the launcher.
6. Replace the README `docker ps`/`docker inspect` block with an `agents-safe show` example; say TCP and UDP.
7. Run `go test ./cmd/agents-safe`.

### Phase 5: Real-host proof

Purpose: Prove UDP translation and `show` on Sysbox.
Status: done
Done when: the smoke test compiles and vets here and passes on a Sysbox host.

1. Extend `TestSysboxSessionServiceAccess`: an in-session UDP echo on `127.0.0.1:18085` replying with the peer
   address, and a nested container publishing `127.0.0.1:18086:<p>/udp` replying with its hostname (pinned
   `nestedImage`; verify the nested command with this session's Docker first).
2. Probe both from the host over UDP: `127.0.0.1` and the nested name expected, with `require.Eventually`.
3. Run the agents-safe binary `show --project <worktree>` while the session is held and assert, by regexp
   allowing any spacing: `tcp <ip>:18080`, `udp <ip>:18085`, `<ip>:18082 service-access-loopback (nested
   container)`, `udp <ip>:18086 … (nested container)`; absence of `18084` and of `agents-safe-ses`.
4. Run `go -C tests/smoke vet ./...` and `go -C tests/smoke test ./...` (skips without the smoke env).

### Phase 6: Close-out

Purpose: Leave docs consistent with the implementation.
Status: done
Done when: required gates pass and the plan is in `review/`.

1. Set the design doc `Status:` to implemented for TCP, UDP, and `show` (real-host verification noted separately if
   the smoke run is pending).
2. Run `gofmt`, `make test`, `make lint`, `make check-docs`.
3. Move this plan to `review/` and update `docs/exec-plans/index.md`.

## Validation Gates

- `go test ./internal/container ./internal/launcher/... ./cmd/agents-safe`: pass.
- `make test`: pass.
- `make lint`: no findings.
- `make check-docs`: no problems.
- `make test-smoke-go` on a Sysbox host: `TestSysboxSessionServiceAccess` passes.

## Risks and Constraints

- The development session for this work has no Sysbox: smoke tests run on the developer host only.
- The supervisor's process name is the kernel's 15-character `comm`; renaming the binary changes the filter.
- A session that stops between inspection and exec surfaces as an exec error, not as a stopped state.

## Out of Scope

- IPv6 access, machine-readable output, URL schemes, ports of unpublished nested containers.

## Progress Notes

- 2026-12-09: Phases 1-6 implemented. The final review (controller plus two Codex passes) added: ownership-label
  check before exec, `State.Status` gating, a nested inspect limited to names and port bindings, `ss -e`
  v6only filtering, proxy-only nested labelling, sanitized owners and diagnostics. See
  `docs/reviews/feature-review/2026-12-09-session-show-implementation-review.md`.
- 2026-12-09: Verified live inside an agents-safe session (no Sysbox): UDP translation through a runc container
  carrying the session rules, and the show script plus parser against real sockets.
- 2026-12-09: `make test-smoke-go` on the developer's Sysbox host: `TestSysboxSessionServiceAccess` passes.
- 2026-12-09: Third Codex pass on the whole branch after `/simplify` (F-016..F-018) addressed; accepted by the owner
  and moved to `completed/`.
