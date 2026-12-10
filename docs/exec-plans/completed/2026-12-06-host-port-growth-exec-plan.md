# Exec Plan: Growing the Forwarded Set of a Live Session

- Status: completed
- Created: 2026-12-06
- Design: `docs/design-docs/host-port-growth.md`
- Scope:
  - `internal/mcpchannel/`, `internal/relay/`, `internal/container/hostmcp.go`
  - `internal/launcher/hostmcp/`, `internal/launcher/` (host MCP, fingerprint, lifecycle, requests)
  - `internal/launcher/launchplan/`, `internal/launcher/dockercli/`, `container/Dockerfile`
  - `tests/smoke/`
  - docs: the four documents in section 10 of the design, the design itself, `docs/design-docs/index.md`

> For agentic workers: REQUIRED SUB-SKILL: superpowers:subagent-driven-development. Read the design before your
> task. One task is one phase and one local commit on `ports-customization-improvements`; nothing is pushed. Work
> test-first and leave the tree green.

## Objective

A launch adds `[host_ports]` entries to a running or stopped session without recreating the container, by
rebuilding the relay sidecar; the session's `.agents-safe` directory is read-only. Behaviour follows the design;
this plan fixes names, interfaces, order, and tests.

## Done Criteria

- A port added to `[host_ports]` is forwarded into a running session by the next launch; the container ID is kept.
- Every session with forwarding enabled and a usable runtime directory has a channel and a relay, even for an empty
  set.
- Discovered MCP endpoints never enter a live session; removed entries are warned about and kept until restart.
- The creation fingerprint (schema 10) no longer hashes endpoints and hashes "forwarding disabled".
- The image declares `agents-safe.channel-protocol=2`; creation refuses an image without it.
- `<worktree>/.agents-safe` is mounted read-only and created when absent.
- `make lint`, `make test`, `make check-docs`, and `go -C tests/smoke vet ./...` pass.

## Current Baseline

- `planHostMCP` (`internal/launcher/host_mcp.go`) merges discovered MCP endpoints and host ports into one set; an
  empty set means no channel, no sidecar, no env var, label `absent`.
- `serve` reads the full endpoint list from `AGENTS_SAFE_HOST_MCP`, binds listeners, then opens a lease that carries
  only a role byte. Socket names are `e<index>.sock` over the sorted set.
- The relay requires at least one endpoint; a probe gets one byte, `R` or `N`.
- The fingerprint (schema 9) hashes `host_mcp_endpoints` and `no_host_ports`.
- Reuse requires an equal fingerprint, so any set change is a mismatch.

## Implementation Decisions

- Socket name: `mcpchannel.SocketNameFor(address string) string` returns `"e" + first 8 hex chars of
  sha256(address) + ".sock"`; launcher and relay both call it (design §5).
- Listen expansion moves to `mcpchannel.ListenAddresses(host string, port int) []string`; `hostmcp.Endpoint.Listen`
  delegates to it.
- Lease wire format: newline-delimited JSON after the role byte `L`. Relay to `serve`: one `mcpchannel.EndpointList`
  line. `serve` to relay: `mcpchannel.Status` lines.
- Probe reply: `mcpchannel.ReadyWithStatus` (`'S'`) followed by one `Status` JSON line, or `NotReady`. The launcher
  also accepts the legacy `Ready` (`'R'`) byte with no status.
- Environment: `AGENTS_SAFE_HOST_MCP` holds the container channel directory (`/run/agents-safe-host-mcp`).
- Labels: a channel with an empty set records `""` in `agents-safe.host-mcp`; a session without a channel records
  `absent`. The sidecar's own `agents-safe.host-mcp` label is the retained set while it runs.
- Growth planning is pure: `hostmcp.PlanGrowth` and `hostmcp.RetainCreation` (Task 4) carry every rule of design
  §1 and §2; the launcher only applies their result.
- Image protocol: Dockerfile final stage `LABEL agents-safe.channel-protocol="2"`; constant
  `launcher.channelProtocolLabel`, value `channelProtocolVersion = "2"`.
- Fingerprint: field `NoHostPorts` keeps JSON key `no_host_ports` but carries `noHostPorts || !plan.HostMCPChannel`;
  `HostMCPEndpoints` is removed; `launchConfigSchemaVersion = 10`.
- `.agents-safe` mount: `launchplan.Plan.LauncherConfigDir` = `<WorktreeRoot>/.agents-safe`, a launcher-derived
  read-only bind at the same path; cold creation materializes it like the worktree registry.
- Sysbox: this host has no `sysbox-runc`. The read-only nesting is checked with plain Docker in Task 7 and with
  Sysbox only by the smoke tests of Task 8, which the owner runs.

## Phases

### Phase 1: Channel Wire Contract
Purpose: Define socket names, listen expansion, and lease frames in one shared package.
Status: done
Done when: `internal/mcpchannel` exports the names below with unit tests, and existing callers compile.

1. Add to `internal/mcpchannel/channel.go`:
   - `SocketNameFor(address string) string`;
   - `ListenAddresses(host string, port int) []string` (`localhost` gives `127.0.0.1:p` and `[::1]:p`; a literal
     gives itself);
   - `type EndpointList struct { Endpoints []ListedEndpoint \`json:"endpoints"\` }`,
     `type ListedEndpoint struct { Socket string \`json:"socket"\`; Listen []string \`json:"listen"\` }`
     (`Socket` is the bare file name);
   - `type Status struct { Addresses []AddressStatus \`json:"addresses"\` }`,
     `type AddressStatus struct { Address, State, Error string }` with JSON keys `address`, `state`, `error`,
     and constants `StateBound = "bound"`, `StateFailed = "failed"`, `StateSkipped = "skipped"`;
   - `WriteFrame(w io.Writer, value any) error` and `ReadFrame(r *bufio.Reader, value any) error` (one JSON line);
   - `ReadyWithStatus byte = 'S'`.
2. Keep `SocketName(index)` and `Endpoint` for the legacy relay path until Phase 3 removes their last user.
3. Make `hostmcp.Endpoint.Listen` call `mcpchannel.ListenAddresses`.
4. Tests: `TestSocketNameForIsStableAndShort` (same address gives the same name; length 14; two addresses of one
   set differ), `TestListenAddresses`, `TestFrameRoundTrip`.

### Phase 2: Relay Serves Any Set and Carries the List
Purpose: Let the relay run with zero endpoints, name sockets by digest, and exchange list and status on the lease.
Status: done
Done when: relay tests prove the list is sent on every lease and probes return the latest status.

1. In `internal/relay/relay.go`: drop the "at least one endpoint" rule; bind `SocketNameFor(endpoint)` per
   endpoint; fail `Run` if two endpoints produce one name.
2. On a lease: write one `EndpointList` (socket names plus `ListenAddresses` of each endpoint), then read `Status`
   frames until EOF and store the latest. EOF keeps today's meaning; a read error keeps today's meaning.
3. Probe: `ReadyWithStatus` plus the latest `Status` only when a lease is held, a status has arrived, and the channel
   is not shutting down; otherwise `NotReady`.
4. Tests in `internal/relay/relay_test.go`: `TestRelayRunsWithZeroEndpoints`, `TestRelaySendsListOnEveryLease`
   (two successive leases each receive the list), `TestProbeNotReadyUntilFirstStatus`,
   `TestProbeReturnsLatestStatus`, `TestRelayRejectsSocketNameCollision`.

### Phase 3: Serve Takes the Set from the Lease
Purpose: Make `serve` bind from the lease list, keep listeners across relay rebuilds, and report bind status.
Status: done
Done when: container tests cover bootstrap, a second list, address handover, retry, and fatal bootstrap.

1. `hostMCPEndpointsFromEnvironment` becomes `hostMCPChannelFromEnvironment(lookup) (dir string, enabled bool,
   err error)`; the value must be an absolute path.
2. `startHostMCP(sessionCtx, bootstrapCtx, dir, logger)`: dial the lease (bounded by `bootstrapCtx`), read the list,
   bind. Bootstrap rule: any failed address is fatal except a derived `localhost` leg with an unavailable family;
   on a fatal failure close the lease without sending a status and return the error. Otherwise send the status.
3. Listeners are keyed by address: `map[string]*forwardedListener` with the socket path held atomically; `forward`
   reads the current socket per connection; an address owned by no entry closes each connection and logs it.
4. On each re-established lease: read the list, bind new addresses (non-fatal), move existing listeners to the
   socket of the entry that now owns their address, send the status.
5. Retry failed addresses every `LeaseRetryInterval` in the background; send a new status when one changes.
6. Remove `mcpchannel.SocketName` and `mcpchannel.Endpoint` if nothing uses them.
7. Tests in `internal/container/hostmcp_test.go`: `TestServeBindsFromLeaseList`, `TestServeEmptyListHoldsLease`,
   `TestServeSecondListAddsListenersAndKeepsOld`, `TestServeMovesListenerToNewOwner`,
   `TestServeListenerWithoutOwnerClosesConnections`, `TestServeFatalBootstrapSendsNoStatus`,
   `TestServeReportsAndRetriesOccupiedLegDuringGrowth`, `TestServeListenerSurvivesLeaseLoss`.

### Phase 4: Pure Growth Planning in `hostmcp`
Purpose: Encode design §1 and §2 as pure functions the launcher applies.
Status: done
Done when: table tests cover every outcome of design §1 and §2.

1. `Set.Label()` returns `""` for an empty set; `ParseLabel("")` returns an empty set; `AbsentLabel` stays for "no
   channel" and is written by the launcher, not by `Label()`.
2. `RetainCreation(creation, discovered, growable Set) Set`: creation entries whose address is still resolved by
   either set, names taken from the resolution.
3. `PlanGrowth(retained, discovered, growable Set, builtin bool) (Growth, error)` with
   `type Growth struct { Relay Set; Added, Removed, NewMCP []Endpoint; Skipped []SkippedEntry; BuiltinOmitted error }`
   and `type SkippedEntry struct { Entry, Holder Endpoint }`. Rules: design §1 outcomes; collision of an added entry
   with a still-configured relay entry returns `*CollisionError`; with an unconfigured retained entry goes to
   `Skipped`; the built-in port goes to `BuiltinOmitted`; `NewMCP` never enters `Relay`.
4. `HostPortsHint(endpoint Endpoint) string` returns the new-MCP warning suffix for hosts `localhost`, `127.0.0.1`, `::1`, and the empty string otherwise.
5. `validateSocketPaths` uses `SocketNameFor` of each endpoint; `NewChannel`/`ChannelAvailable` take
   `endpoints []Endpoint` instead of a count. Remove `Set.Environment`.
6. Tests in `internal/launcher/hostmcp/growth_test.go`: `TestRetainCreation`, `TestPlanGrowth` (added, nothing
   added, removed, new MCP with and without hint, skipped, explicit collision, built-in collision, empty retained).

### Phase 5: Fingerprint and Image Protocol
Purpose: Stop hashing endpoints and refuse images that predate the protocol.
Status: done
Done when: fingerprint and image-label tests pass and the image builds with the label.

1. `launch_fingerprint.go`: remove `HostMCPEndpoints` and the `endpoints` parameter; schema version 10; the
   `noHostPorts` argument becomes `forwardingDisabled`, computed by the caller as
   `options.NoHostPorts || !plan.HostMCPChannel`.
2. `dockercli.ImageInspection.Config` gains `Labels map[string]string \`json:"Labels"\``.
3. `container/Dockerfile` final stage: `LABEL agents-safe.channel-protocol="2"`.
4. In `resolveHostMCPImage` (cold path, forwarding enabled): inspect the image ID and fail with
   "image %q does not declare agents-safe.channel-protocol 2; rebuild it (make docker-build)" when the label differs.
5. Tests: `TestFingerprintIgnoresEndpoints`, `TestFingerprintChangesWhenForwardingDisabled` (flag and omitted role),
   `TestColdCreateRejectsImageWithoutChannelProtocol`.
6. Run `make docker-build`; report an environment failure separately if Docker cannot build.

### Phase 6: Launcher Lifecycle
Purpose: Create every enabled session with a channel and relay, grow running and stopped sessions, and warn.
Status: done
Done when: lifecycle tests with the fake Docker runner cover the design's outcomes and `make test` passes.

1. `hostMCPPlan` gains `enabled bool`, `discovered`, `growable hostmcp.Set`, `creationErr error` (a deferred
   non-built-in collision, returned only on the cold path), and `channelErr error` (channel unavailable).
2. `planHostMCP`: compute the three sets; never fail on a collision before inspection; decide `enabled`.
3. Cold path: channel unavailable with explicit entries fails (today's message); with an empty or built-in-only set
   creates without a channel and prints "warning: no host port channel is available; this session cannot forward
   ports added later". Otherwise allocate a channel and start a relay for any set, empty included.
4. Session request: env `AGENTS_SAFE_HOST_MCP=/run/agents-safe-host-mcp`, the channel mount, the channel label,
   and `agents-safe.host-mcp` = creation `Label()` (or `absent` without a channel).
5. Join of a running session (`reuseHostMCP`): inspect the sidecar; retained = its label, or `RetainCreation` when it
   is missing; `PlanGrowth`; if `Added` is non-empty or no sidecar runs, stop the sidecar (`stopSidecar`) and
   `ensureSidecar` with `Growth.Relay`; await readiness; print the warnings and the banner (design worked example).
6. Restart of a stopped session (`prepareHostMCPRestart`): relay set = `PlanGrowth(RetainCreation(...))`; a forced
   mismatch keeps the creation label only.
7. Session without a channel: growable entries missing from its label print one warning naming them; the command
   starts.
8. `mcpchannel.Probe` returns `(ready bool, status mcpchannel.Status, err error)`; the launcher prints one warning
   per failed address after growth and on each later launch.
9. Tests in `internal/launcher/host_mcp_growth_test.go`: `TestColdCreateEmptySetStartsRelay`,
   `TestJoinAddsHostPortByReplacingSidecar`, `TestJoinWithoutChangesKeepsSidecar`,
   `TestJoinNeverAddsNewMCPEndpoint`, `TestJoinWarnsRemovedEntry`, `TestJoinRecreatesMissingSidecarWithRetainedSet`,
   `TestRestartDropsUnconfiguredCreationEntry`, `TestForcedRestartUsesCreationLabel`,
   `TestJoinWithoutChannelWarnsAndRuns`, `TestJoinWithoutRuntimeDirStillGrows`,
   `TestColdCreateExplicitPortWithoutChannelFails`, `TestJoinWarnsFailedAddress`,
   `TestForcedJoinOfLegacySessionLeavesRelay`.

### Phase 7: Read-only Launcher Configuration
Purpose: Keep agents from editing the launcher configuration by mistake.
Status: done
Done when: the mount plan holds the read-only bind, cold creation creates an absent directory, and plain Docker
shows a nested read-only bind is enforced.

1. `launchplan.Resolve`: append a launcher-derived logical mount `{Source, Target: <WorktreeRoot>/.agents-safe,
   ReadOnly: true}` after the registry mount; set `Plan.LauncherConfigDir`.
2. `acquireContainer` cold path: `materializeHostDirectory("launcher configuration", plan.LauncherConfigDir)` next to
   the registry.
3. Tests: `TestResolveMountsLauncherConfigReadOnly` (regular and linked worktree),
   `TestColdCreateMaterializesLauncherConfigDir`.
4. Plain Docker check (no Sysbox): bind a temp dir read-write and its `.agents-safe` child read-only into
   `busybox`; writing into the child fails, writing beside it succeeds. Record the result in Progress Notes.

### Phase 8: Smoke Tests
Purpose: Prove growth and the read-only directory on a real Sysbox host.
Status: done
Done when: `go -C tests/smoke vet ./...` passes; the tests are written for the owner to run.

1. Add `tests/smoke/sysbox_host_port_growth_test.go` with the six smoke cases of the design's Test Plan, reusing
   `newProbeArtifacts`, `writeHostPortsConfig`, and the existing probe helpers.
2. Update `tests/smoke/README.md`.

### Phase 9: Documentation
Purpose: Make the four affected design documents match the code.
Status: done
Done when: every bullet of design §10 is applied, the design says `Status: Implemented`, and `make check-docs`
passes.

1. Apply design §10 to `host-mcp-forwarding.md`, `host-port-forwarding.md`, `project-launcher-configuration.md`,
   `agents-safe.md`.
2. Set the design's status to Implemented and update `docs/design-docs/index.md` if wording changed.

## Validation Gates

- `gofmt -l cmd internal tests` prints nothing.
- `go vet ./...` exits 0.
- `make lint` reports 0 issues (`GOLANGCI_LINT_CACHE` and `XDG_CACHE_HOME` pointed at a writable directory).
- `make test` exits 0.
- `make check-docs` passes.
- `go -C tests/smoke vet ./...` exits 0.
- `make docker-build` succeeds, or the failure is reported as an environment failure.
- `grep -rn "SocketName(" --include=*.go internal` matches nothing after Phase 3.
- `make test-smoke-go` passes on a Sysbox host (owner; not available here).

## Risks and Constraints

- Sysbox nested read-only binds are not verified here; the smoke test is the proof.
- The fingerprint bump makes every existing session a mismatch once; `--force-exec` keeps them usable.
- No new dependency; standard library only.
- Lines stay within 120 characters; Go files are `gofmt`ed.

## Out of Scope

- Live relay extension without closing connections (TD-9).
- Protecting product configurations (TD-10).
- Concurrent launches.
- Hostile-agent bypasses of the read-only directory.

## Review Focus

- Legacy session after upgrade: a v9 session is a mismatch; `--force-exec` must not touch its relay or probe it.
  Test in Phase 6: `TestForcedJoinOfLegacySessionLeavesRelay`.
- Relay rebuild during a live connection: the container listener survives and the next connection reaches the new
  relay. Test in Phase 3: `TestServeListenerSurvivesLeaseLoss`.
- Empty set with a channel: readiness must not wait for a status that an empty list still sends. Test in Phase 2:
  `TestRelayRunsWithZeroEndpoints` asserts a probe becomes ready.
- Port already used inside the session when it is added: warn, do not fail. Test in Phase 3:
  `TestServeReportsAndRetriesOccupiedLegDuringGrowth`; Phase 6: `TestJoinWarnsFailedAddress`.
- Joining from a terminal without `XDG_RUNTIME_DIR`: adoption uses the channel label path, so growth still works.
  Test in Phase 6: `TestJoinWithoutRuntimeDirStillGrows`.

## Progress Notes

- 2026-12-06: design approved by the owner after three Codex design-review rounds
  (`docs/reviews/feature-review/2026-12-06-host-port-growth-design-review.md`).
- 2026-12-06: phases 1 to 9 are implemented on `ports-customization-improvements`, one local commit per phase.
- 2026-12-06: plain-Docker nested read-only check (Phase 7 step 4), run with
  `docker run --rm -v $S:/w -v $S/.agents-safe:/w/.agents-safe:ro busybox`: writing beside the child succeeded, and
  writing into the child failed with "Read-only file system". The host `.agents-safe` stayed empty. Sysbox itself is
  not covered by this check.
- 2026-12-06: the Sysbox smoke tests (`tests/smoke/sysbox_host_port_growth_test.go`) compile and pass
  `go -C tests/smoke vet ./...`, but were not run on this host, which has no `sysbox-runc`. The owner runs
  `make test-smoke-go` on a Sysbox host.
- 2026-12-06: section 8 was corrected after review I-014: a forced restart of a stopped legacy session rebuilds the
  sidecar from the session's own image, so the legacy relay and `serve` keep their own protocol; no gap remains.
- 2026-12-06: implementation reviewed by Codex (`gpt-6-astra`) and Claude Fable in two rounds, with a `/simplify`
  pass between them (`docs/reviews/feature-review/2026-12-06-host-port-growth-implementation-review.md`). Review
  fixes changed two interfaces named in Phase 4: `Growth.NewMCP` carries each endpoint's hint, and the listener key
  moved to `mcpchannel.ListenerKey`. I-012 (a test joining the real relay and `serve`) is deferred.
- 2026-12-06: moved to `review/` for owner acceptance; Sysbox smoke tests are still to be run by the owner.
