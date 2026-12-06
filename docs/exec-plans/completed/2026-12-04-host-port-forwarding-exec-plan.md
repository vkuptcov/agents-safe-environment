# Host Port Forwarding Execution Plan

Status: completed
Created: 2026-12-04
Design: [Host Port Forwarding](../../design-docs/host-port-forwarding.md)
Scope:

- `internal/launcher/hostmcp/`, `internal/launcher/projectenv/`, `internal/launcher/`, `internal/launcher/launchplan/`
- `internal/cli/`, `internal/launchcli/`, `cmd/*-safe/`
- `container/cline-safe-update`, `tests/smoke/`
- docs: the design docs listed in Task 6, `ARCHITECTURE.md`, `README.md`, `docs/dependencies.md`

> For agentic workers: implement one task at a time, test-first, and leave the tree green after each phase.
> Read the design doc before the task. Each task is one phase and one commit.

## Objective

Replace the Ollama-specific forward on branch `cline-support` with the neutral `[host_ports]` contract, so that one
named port set is forwarded to every session and any product launcher can join any session. The branch must end
merge-ready: no Ollama-specific configuration, flag, label, or reuse path remains.

## Done Criteria

- `[host_ports]` in `common.toml` or `config.toml` selects the forwarded ports; with no section the set is
  `ollama = 11434`.
- `--no-host-ports` and `common.no_host_ports` disable the whole relay; `common.no_host_mcp` works as an alias;
  `--no-host-mcp` and `--ollama-enabled` are unknown flags.
- `grep -rni ollama --include=*.go .` matches only the built-in port name and its tests.
- No `agents-safe.ollama` label, `ollamaMismatch`, or `[ollama]` section exists in code or current docs.
- Review findings F-006, F-009, and F-010 of the implementation review are fixed.
- `make lint`, `make test`, and `make check-docs` pass.

## Current Baseline

- Branch `cline-support` at `3e6ed36` implements `[ollama] mode/url`, `ollama_enabled` per product,
  `--ollama-enabled`, the `agents-safe.ollama` label, and asymmetric reuse (`ollamaMismatch`).
- `planHostMCP` keeps a separate `mcp` set for the fingerprint and a merged `set` for the relay.
- `reuseHostMCP`, `reuseHostMCPAfterWait`, and `prepareHostMCPRestart` were changed to recover a recorded relay for
  launches that request nothing. `main` holds the released versions of these functions.
- `main` is `9b8bc6d`; fingerprint schema version is 8 on `main` and 9 on the branch.

## Implementation Decisions

- Port type: `projectenv.HostPort{Name string; Port int}`; `ProjectConfig.HostPorts map[string]int` with TOML key
  `host_ports`. A nil map means "no section", a non-nil map (also empty) means an explicit section.
- Built-in default: `projectenv.BuiltinHostPortName = "ollama"`, `projectenv.BuiltinHostPort = 11434`.
- Resolution: `projectenv.ResolveHostPorts(config) (ports []HostPort, builtin bool)`, sorted by name.
- Endpoint: `hostmcp.PortEndpoint(name string, port int) Endpoint` returns host `localhost`, the port, and the
  name `host_ports:<name>`.
- Channel check: `hostmcp.ChannelAvailable(lookupEnv, projectKey, endpoints) error` runs the runtime-directory and
  socket-path checks of `NewChannel` without creating anything.
- Switch name in Go: `NoHostMCP` becomes `NoHostPorts` in config, options, overrides, attempt, and fingerprint
  (JSON key `no_host_ports`). Other `hostmcp`/`host-mcp` names stay.
- Fingerprint: the merged set is hashed again, as on `main`. Schema version stays 9; no released launcher used it.
- Reuse: restore the `main` behaviour of `reuseHostMCPAfterWait`, `reuseHostMCP`, `prepareHostMCPRestart`, and
  `validateRunningFingerprint`. Keep the branch's Cline MCP source and pointer-receiver `removeCandidate`.
- Banner: `Forwarding host endpoints: <names> -> <address>` for every endpoint.
- Options carry the ports: `launchplan.Options.HostPorts []projectenv.HostPort` and `HostPortsBuiltin bool`, set in
  `ResolveProjectConfig`. `OllamaURL` and the per-product resolution in `internal/cli` are removed.
- Commits: one local commit per phase on `cline-support`; nothing is pushed.

## Review Focus

Failure modes the design implies that are easy to miss. Each one has a test in the phase that owns the code.

- An MCP server on `localhost:<port>` equal to a configured port shares one endpoint with both names, and the set
  is then not "built-in only" (Task 3).
- A recorded `agents-safe.host-mcp` label that contains `localhost:<port>` endpoints parses back in the same order
  (Task 1).
- A port given as a string, `0`, `65536`, or twice under two names fails with a message that names the key
  (Task 2).
- An empty `[host_ports]` in `config.toml` over ports in `common.toml` forwards nothing and prints the override
  warning (Task 2).
- `--no-host-ports` with valid ports and a malformed product MCP file creates no relay at all (Task 3).

## Phases

### Task 1: hostmcp primitives

Purpose: Give the launcher the port endpoint, a neutral collision message, and a channel pre-check.
Status: done
Done when: `go test ./internal/launcher/hostmcp/` passes with the new tests.

Files: `internal/launcher/hostmcp/endpoint.go`, `channel.go`, new `ports_test.go`; existing tests that assert the
changed message texts.

Interfaces produced:

- `func PortEndpoint(name string, port int) Endpoint`
- `const PortNameQualifier = "host_ports:"`
- `func ChannelAvailable(lookupEnv func(string) (string, bool), projectKey string, endpoints int) error`

Tasks:

1. Add `TestPortEndpointListensOnBothLoopbacks`: `PortEndpoint("ollama", 11434)` has `Address()` `localhost:11434`,
   `Listen()` `127.0.0.1:11434` and `[::1]:11434`, and `Names` `["host_ports:ollama"]`.
2. Add `TestMergeSharesPortWithLocalhostMCPServer`: merging it with an MCP endpoint `localhost:11434` named
   `codex:x` gives one endpoint with both names.
3. Add `TestMergeRejectsPortAgainstLoopbackLiteral`: merging with an MCP endpoint `127.0.0.1:11434` returns a
   `*CollisionError` whose text starts with `host endpoints` and names both entries.
4. Add `TestParseLabelRoundTripsPortEndpoints`: `ParseLabel(set.Label())` of a set with `localhost:4000` and
   `localhost:11434` returns the same addresses in the same order.
5. Add `TestChannelAvailable`: unset `XDG_RUNTIME_DIR` returns the runtime-directory error; a valid directory
   returns nil and creates no file under it; an over-long runtime path returns the socket-path error.
6. Implement `PortEndpoint` and `ChannelAvailable`. `ChannelAvailable` must not create a directory.
7. Change the collision text to `host endpoints %s (%s) and %s (%s) both need container listener %s; remove one of
   them`. Change both `--no-host-mcp` mentions in `channel.go` to `--no-host-ports`.
8. Do not remove `OllamaEndpoint` yet; Task 4 removes it.

### Task 2: projectenv configuration

Purpose: Parse, layer, validate, and resolve `[host_ports]` and the renamed switch.
Status: done
Done when: `go test ./internal/launcher/projectenv/ ./internal/launcher/` passes with the new tests.

Files: `internal/launcher/projectenv/config.go`, new `host_ports_test.go`; `internal/launcher/project_config.go`
only for the renamed field.

Interfaces produced:

- `type HostPort struct { Name string; Port int }`
- `const BuiltinHostPortName = "ollama"`, `const BuiltinHostPort = 11434`
- `ProjectConfig.HostPorts map[string]int` (TOML `host_ports,omitempty`)
- `func ResolveHostPorts(config ProjectConfig) (ports []HostPort, builtin bool)`
- `PortableCommonConfig.NoHostPorts bool` (TOML `no_host_ports`), replacing `NoHostMCP`

Tasks:

1. Tests for resolution: no section gives `[{ollama 11434}], true`; a section gives its entries sorted by name and
   `false`; an empty section gives an empty list and `false`.
2. Tests for layers: the section in `common.toml` only, in `config.toml` only, and in both. The local section
   replaces the tracked one without merging; an empty local section cancels tracked ports.
3. Test for the override warning: differing sections in both files give exactly one warning
   `config.toml overrides common.toml for "host_ports"`; equal sections give none.
4. Tests for validation: port `0`, `65536`, a string value, a name with `-` or upper case, and two names with one
   port each fail; the duplicate-port message names both names.
5. Tests for the switch: `no_host_ports` in each layer; `no_host_mcp` as an alias in each layer with `true` and
   `false`; both keys in one file fail and the message names `common.no_host_ports`; `common.toml` with
   `no_host_mcp = true` under `config.toml` with `no_host_ports = false` gives the override warning for
   `"common.no_host_ports"`.
6. Test that `EncodeCommon` and `EncodeLocal` output contains `no_host_ports`, no `no_host_mcp`, and no
   `[host_ports]`.
7. Implement: overlay fields, section presence through TOML metadata, alias handling, canonical keys in the
   per-layer value map, validation in `Validate`, `ResolveHostPorts`, and `cloneConfig` for the map.
8. Rename the Go field `NoHostMCP` to `NoHostPorts` in `projectenv` and fix its uses in `project_config.go`.
   Leave `launchplan.Options.NoHostMCP` and the CLI flag for Task 3 and Task 4.
9. Keep all Ollama configuration working in this phase.

### Task 3: launcher switch-over

Purpose: Forward the resolved ports through the relay and remove Ollama-specific launch and reuse behaviour.
Status: done
Done when: `go test ./internal/... ./cmd/...` passes and no launcher code reads an Ollama request.

Files: `internal/launcher/launchplan/plan.go`, `internal/launcher/project_config.go`, `launcher.go`, `host_mcp.go`,
`container_lifecycle.go`, `docker_requests.go`, `launch_fingerprint.go`, `internal/cli/cli.go`; tests: delete
`internal/launcher/ollama_test.go`, add `internal/launcher/host_ports_test.go`, adjust existing tests.

Interfaces consumed: Task 1 and Task 2 interfaces.

Interfaces produced:

- `launchplan.Options.HostPorts []projectenv.HostPort`, `Options.HostPortsBuiltin bool`, `Options.NoHostPorts bool`
- `Options.OllamaURL` and `Options.NoHostMCP` removed

Tasks:

1. Set `HostPorts` and `HostPortsBuiltin` in `ResolveProjectConfig` from `projectenv.ResolveHostPorts`.
2. Rewrite `planHostMCP` to this order:
   - return an empty set when `NoHostPorts` is set or the `host_mcp_channel` role is absent, reading no product
     file and printing no extra warning;
   - discover the MCP set;
   - merge it with the port endpoints; on a `*hostmcp.CollisionError` with a built-in port, print one warning that
     names the port and use the MCP set alone; any other error fails;
   - when the ports are built-in and the MCP set is empty, call `hostmcp.ChannelAvailable`; on error print one
     warning that names the port and the cause, and use an empty set.
3. Keep one `set` in `hostMCPPlan`; remove the `mcp` and `ollama` fields and `ollamaLabel`.
4. Hash the merged set in `creationFingerprint`; rename the input field to `NoHostPorts` with JSON key
   `no_host_ports`; update the schema-version comment.
5. Remove the `agents-safe.ollama` label, `ollamaMismatch`, `forwardedOllama`, and `ollamaMismatchError`.
6. Restore `validateRunningFingerprint`, `reuseHostMCPAfterWait`, `reuseHostMCP`, and `prepareHostMCPRestart` to
   their `main` behaviour (`git show main:internal/launcher/host_mcp.go`,
   `git show main:internal/launcher/container_lifecycle.go`). Keep `hostMCPSources` with the Cline source.
7. Print `Forwarding host endpoints: <line>` for each banner line of the set, in every place that printed a banner.
8. In `internal/cli/cli.go` remove the `--ollama-enabled` flag and the `ResolveOllamaRequest` block.
9. Tests in `host_ports_test.go`:
   - default config and no MCP: the create request carries `AGENTS_SAFE_HOST_MCP` with `127.0.0.1:11434` and
     `[::1]:11434`, the label `localhost:11434`, and no `agents-safe.ollama` label;
   - two launches that differ only in product produce the same fingerprint; a changed port list changes it;
   - built-in port against an MCP server on `127.0.0.1:11434`: one warning, the MCP endpoint is kept, launch
     succeeds; the same with an explicit section fails with the collision error;
   - missing `XDG_RUNTIME_DIR`: built-in only gives one warning and an empty set; an explicit section fails at
     channel creation with a message that names `--no-host-ports`; an explicit empty section launches silently;
   - MCP server on `localhost:11434` plus built-in port and missing `XDG_RUNTIME_DIR` fails, not warns;
   - `NoHostPorts` with valid ports and a malformed Codex `config.toml`: no discovery error, no channel, no
     sidecar request, no channel mount, no `AGENTS_SAFE_HOST_MCP`;
   - a launch with an empty set joins a running session that recorded an empty set without inspecting a relay.
10. Keep `TestPrepareHostMCPRestartRebuildsRecordedRelayForForcedMismatch` passing unchanged in meaning.

### Task 4: CLI surface and removal of the Ollama configuration

Purpose: Rename the public switch and delete every remaining Ollama-specific name.
Status: done
Done when: `go test ./...` passes and the Done Criteria grep holds.

Files: `internal/cli/cli.go`, `internal/launchcli/`, `internal/launcher/project_config.go`,
`internal/launcher/launchplan/plan.go`, `internal/launcher/launcher.go`, `internal/launcher/projectenv/config.go`,
`internal/launcher/hostmcp/discovery.go`, `cmd/*-safe/main.go`, and their tests; delete
`internal/launcher/projectenv/ollama_test.go`.

Tasks:

1. Rename the flag to `--no-host-ports` with help text
   `disable host forwarding: no product config read, no ports, no relay, no mount`. Rename the override fields to
   `NoHostPorts`; `Options.NoHostMCP` was already renamed in Task 3.
   Add a CLI test that `--no-host-mcp` and `--ollama-enabled` are rejected.
2. Update the usage text in every `cmd/*-safe/main.go`.
3. Remove from `projectenv`: `OllamaConfig`, `OllamaMode`, `DefaultOllamaURL`, `ResolveOllamaRequest`,
   `validateOllama`, the `ollama_enabled` keys and overlays, `ProductAgents`, and the `[ollama]` part of
   `EncodeCommon`. `AgentsConfig` returns to the empty struct it is on `main`.
4. Remove `hostmcp.OllamaEndpoint` and `OllamaName`. Remove the Ollama defaults from `DefaultProjectConfig`.
5. Add a config test: a file with an `[ollama]` section or an `ollama_enabled` key fails as an unknown setting.
6. Replace or delete tests that used the removed names; keep their non-Ollama assertions.

### Task 5: remaining review findings

Purpose: Close F-006, F-009, and F-010 of the implementation review.
Status: done
Done when: the three findings have a fix and a response in the review report.

Tasks:

1. F-006: in `hostMCPSources`, translate the Codex and Claude source paths through the carrying bind the way the
   Cline branch does. Add a test with a `codex_home` role absorbed by an ancestor `additional` mount: the Codex
   source is the role's own host directory.
2. F-010: remove the `AGENTS_SAFE_NPM_REGISTRY` override from `container/cline-safe-update`; the registry is the
   fixed `https://registry.npmjs.org`. Run `bash -n container/cline-safe-update`.
3. F-009: add the Cline npm channel to "Approved Runtime Update Channel" in `docs/dependencies.md`, dated
   2026-12-04, and extend the `curl` note.

### Task 6: documentation

Purpose: Make every current document describe the implemented contract.
Status: done
Done when: `make check-docs` passes and no current doc mentions `[ollama]`, `ollama_enabled`, `--ollama-enabled`,
`agents-safe.ollama`, or `--no-host-mcp` as current behaviour.

Tasks:

1. `docs/design-docs/host-port-forwarding.md`: set `Status: Implemented`; drop the "replaces" paragraph in Scope.
2. `docs/design-docs/cline-safe.md`: remove sections 5 and 6 and renumber; Cline reaches Ollama through the
   built-in `ollama` port; update title, scope, chosen shape, success criteria, tradeoff, non-goals, test plan, and
   code map.
3. `docs/design-docs/host-mcp-forwarding.md`: `--no-host-ports`; the set also contains `[host_ports]` entries; the
   new banner text; narrow the repository-controlled rule to product configuration.
4. `docs/design-docs/project-launcher-configuration.md`: `[host_ports]`, `no_host_ports` and its alias, the
   fingerprint field, removal of `[ollama]` and `ollama_enabled`.
5. `docs/design-docs/claude-safe.md`, `host-backed-dependency-caches.md`, `agents-safe.md`, `index.md`,
   `ARCHITECTURE.md`, `README.md`, `docs/exec-plans/index.md`: rename the flag, add the new design doc and this plan.
6. Update the package comment of `internal/launcher/hostmcp` to the narrowed rule.

### Task 7: smoke tests and gates

Purpose: Prove the whole change against the repository gates.
Status: done
Done when: every Validation Gate below has a recorded result.

Tasks:

1. Update `tests/smoke/sysbox_cline_test.go` to `[host_ports]`: a stub server on a host loopback port answers in
   the container on `127.0.0.1` and `localhost`; `cline-safe` joins a session created by `codex-safe`.
2. Run the Validation Gates and record the results in Progress Notes.

### Task 8: review and fixes

Purpose: Review the finished branch and fix what the review finds.
Status: done
Done when: the implementation review report has no open P1 or P2 finding.

Tasks:

1. Review `main...HEAD` in this session and with Codex (`gpt-6-astra`); write the report under
   `docs/reviews/feature-review/`.
2. Fix the findings, add implementation responses, and rerun the gates.
3. Move this plan to `docs/exec-plans/review/` with `Status: in review`.

## Validation Gates

- `gofmt -l cmd internal tests` prints nothing.
- `go vet ./...` exits 0.
- `make lint` exits 0.
- `make test` exits 0.
- `make check-docs` exits 0.
- `go vet ./tests/smoke/...` exits 0, so the smoke tests compile.
- `bash -n container/cline-safe-update` exits 0.
- `grep -rni "ollama" --include=*.go cmd internal` lists only the built-in port name, its constant, and tests of it.
- `make test-smoke-go` on a Sysbox host. This environment has no `sysbox-runc` runtime, so the gate is reported as
  an environment blocker unless a Sysbox host is available.

## Risks and Constraints

- Restoring the `main` reuse functions can drop a branch fix that is unrelated to Ollama. Compare each restored
  function with the branch version and keep changes that the Cline source or `removeCandidate` need.
- Every session now starts a relay by default. Unit tests that assumed "no MCP means no sidecar" need an explicit
  empty `[host_ports]` or `NoHostPorts` instead of a silent expectation change.
- No dependency is added.

## Out of Scope

- Changing the forwarded set of a running session; this is a separate follow-up design.
- Printing the recorded endpoint addresses under `--force-exec`.
- Renaming the `hostmcp` package, the `agents-safe.host-mcp*` labels, or the `host_mcp_channel` role.

## Progress Notes

- 2026-12-04: plan created after the design was approved and reviewed by Codex.
- 2026-12-04: Tasks 1 to 7 implemented, one commit each (`f96c37f`, `6bbc212`, `fbe8398`, `9d520b9`, `ef52f68`,
  `cc7abfa`, `2ed5055`).
- 2026-12-04: Task 8. Reviewed by Claude Code and by Codex (`gpt-6-astra`); the report is
  `docs/reviews/feature-review/2026-12-04-host-port-forwarding-implementation-review.md`. Five findings fixed in
  `b01f222` and `d3b3c8a`; two rejected with a documented boundary. The report has no open P1 or P2 finding.
- 2026-12-04: Validation Gates on the final tree:
  - `gofmt -l cmd internal tests`: no output.
  - `go vet ./...`: exit 0.
  - `make lint`: `0 issues.`
  - `make test`: exit 0.
  - `make check-docs`: pass.
  - `go -C tests/smoke vet ./...`: exit 0.
  - `bash -n container/cline-safe-update`: exit 0.
  - `grep -rni "ollama" --include=*.go cmd internal`: non-test code has only `BuiltinHostPortName`.
  - `make test-smoke-go`: not run. Environment blocker: this host has no `sysbox-runc` runtime. The rewritten
    smoke tests compile but were never executed; run them on a Sysbox host before the merge.
- 2026-12-04: Open for the owner: the design narrows the invariant "the built-in port never makes a launch fail"
  to the two cases of section 5 (review finding F-001).
- 2026-12-06: second Codex review,
  `docs/reviews/feature-review/2026-12-06-host-port-forwarding-implementation-review.md`. Both findings fixed:
  listener collisions compare sockets instead of address text, and `Encode` keeps an explicitly empty
  `[host_ports]` section. Gates rerun with the same results; `make test-smoke-go` still not run.
- 2026-12-06: simplification pass (`faf3faf`) after four cleanup reviews, then review round 3 by Claude Code and
  Codex (`gpt-6-astra`): approved, one missing test added. Report:
  `docs/reviews/feature-review/2026-12-06-host-port-forwarding-simplify-and-round-3-review.md`. The smoke fixture
  now tracks the empty `[host_ports]` section in its baseline commit. Gates rerun with the same results;
  `make test-smoke-go` still not run.
- 2026-12-06: the owner accepted the narrowed invariant of section 5 (review finding F-001 of 2026-12-04). No
  owner decision is open. Remaining before merge: `make test-smoke-go` on a host with Sysbox.
- 2026-12-06: the owner accepted the plan. `make test-smoke-go` was not run in the implementation environment
  (no `sysbox-runc` runtime) and must pass on a host with Sysbox before the branch is merged.
