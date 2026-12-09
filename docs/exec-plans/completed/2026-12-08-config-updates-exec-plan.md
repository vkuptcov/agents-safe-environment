# Configuration Updates Execution Plan

Status: completed

Created: 2026-12-08

Design: [Project Launcher Configuration, section 7](../../design-docs/project-launcher-configuration.md#7-configuration-updates)

Scope:

- `internal/launcher/projectenv/` (text edits, local-content loading, atomic write);
- `internal/launchcli/` (update detection and application);
- `internal/cli/` (launch hint line);
- `cmd/agents-safe/` (`init --update`, init output);
- docs touched by the design change.

> For agentic workers: use superpowers:subagent-driven-development. Steps use checkbox (`- [ ]`) syntax.

## Objective

Detect configuration updates (new mount roles, OMP host ports) for an existing `config.toml`, tell the developer to run
`agents-safe init --update`, and make that command append them safely.

## Done Criteria

- A launch prints `<binary>: run "agents-safe init --update" to add mount roles: <roles>` after the omitted-role
  warnings when the host default offers omitted roles.
- `agents-safe init` on an existing `config.toml` prints the "Updates available" block and leaves the file unchanged.
- `agents-safe init --update` appends roles and ports, preserves existing text, validates, writes atomically.

## Current Baseline

- Omitted optional roles produce `launchplan.Degradation` entries and per-role warnings (`internal/cli/cli.go`
  `printDegradationWarnings`).
- `agents-safe init` on an existing `config.toml` prints a paste-ready `[host_ports]` block
  (`cmd/agents-safe/main.go`, `launchcli.ProposeOMPHostPorts`).

## Global Constraints

- Branch `omp-integration`. Commit locally; never push. Commit trailer exactly:
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` and
  `Claude-Session: https://claude.ai/code/session_01CKybgcQ4zVUJXBt3C3G4o8`.
- No new dependencies. `gofmt`; lines ≤ 120 chars; gates: `go vet ./...`, `make test`, `make lint` with
  `GOLANGCI_LINT_CACHE=/tmp/claude-1000/s/692175189962/scratchpad/lintcache
  XDG_CACHE_HOME=/tmp/claude-1000/s/692175189962/scratchpad/xdg`, `make check-docs`.
- Output copy is fixed by the design section 7 (the hint line, the "Updates available" block, the command name).
- Existing bytes of `config.toml` are never changed by `--update`; only appended or inserted lines are new.
- Print nothing when there is nothing to report (owner rule), except `--update`, which always reports its result.

## Implementation Decisions

- Roles to add = `resolution.Degradations` of the current configuration (roles in the host default but not in the
  config), mapped to the host default `MountConfig` entries, in `degradableRoleOrder`. The product-specific absent
  state-role degradation (`AppendAbsentDegradation`) is not an update.
- Ports = `launchcli.ProposeOMPHostPorts` over the configuration with the roles appended to `Common.Mounts`.
- The `[host_ports]` edit: `projectenv.HostPortsOrigin(root) == "config.toml"` → insert `name = port` lines for
  `proposal.Added` after the `[host_ports]` header line; otherwise append the complete `proposal.Section` as a new
  `[host_ports]` table.
- Role blocks are encoded with the same `toml` encoder and `MountConfig` shape init uses, emitted as
  `[[common.mounts]]` blocks without a `[common]` header line.
- Validation: the new content is loaded with `common.toml` over the host defaults and resolved with
  `launchplan.ResolveWithHostHome`; the plan must contain every added role and the config every added port. Failure
  → no write, error listing the blocks to add by hand.
- Atomic write: temp file in `.agents-safe`, same mode, `os.Rename`. `EROFS`/`EACCES` → error
  `cannot update .agents-safe/config.toml: <cause>; run "agents-safe init --update" on the host`.

## Phases

### Task 1: `projectenv` text edits and local-content loading

Purpose: pure, well-tested building blocks for appending to `config.toml` without touching existing text.

Status: done

Done when: the functions below exist with tests; `make test` passes.

**Files:** `internal/launcher/projectenv/update.go` (+ `update_test.go`); small additions to `config.go` if needed.

**Interfaces — Produces:**
- `ReadLocalConfig(projectRoot string) (content []byte, mode fs.FileMode, err error)` — same regular-file,
  non-symlink rule as loading.
- `LoadLayersWithLocal(projectRoot string, base ProjectConfig, local []byte) (ProjectConfig, []string, error)` —
  `LoadLayers` with `config.toml` content supplied in memory.
- `AppendMounts(content []byte, mounts []MountConfig) ([]byte, error)`.
- `InsertHostPorts(content []byte, ports []HostPort) ([]byte, error)` — after the `[host_ports]` header; error when
  there is no such header line.
- `AppendHostPortsSection(content []byte, section map[string]int) ([]byte, error)` — sorted by name.
- `WriteLocalConfig(projectRoot string, content []byte, mode fs.FileMode) error` — atomic.

- [x] Tests first: appended content keeps the original as an exact prefix (or exact prefix/suffix around the
  insertion); result decodes; content without a trailing newline; header with a trailing comment; inline
  `host_ports = { ... }` and inline `mounts = [...]` make the decoded result fail (so the caller refuses); symlink and
  non-regular file refused; write keeps mode and leaves no temp file; read-only directory returns the error.
- [x] Implement; `make test`, `make lint`; commit `Add config.toml append helpers for configuration updates`.

### Task 2: Detection, `init --update`, init output, launch hint

Purpose: the user-visible feature.

Status: done

Done when: design section 7 behaviour holds; the old paste-ready block is gone; docs match.

**Files:** `internal/launchcli/config_update.go` (+ test), `cmd/agents-safe/main.go` (+ test), `internal/cli/cli.go`
(+ test).

**Interfaces — Produces:**
- `launchcli.ConfigUpdate{Roles []projectenv.MountConfig; Ports OMPPortProposal; Dropped []DroppedRole}` with
  `Empty() bool`; it also keeps, unexported, the launch check and the layered configuration it was detected over.
- `launchcli.DetectConfigUpdate(project gitproject.Project, host launcher.HostEnvironment,
  lookupEnv func(string) (string, bool)) (ConfigUpdate, error)`.
- `launchcli.ApplyConfigUpdate(update ConfigUpdate) error`, over the update `DetectConfigUpdate` returned.

- [x] Tests first:
  - detection: old full snapshot without `cline_state`/`omp_state` on a host that has both → both roles, canonical
    order; with `~/.omp/agent/models.yml` naming `127.0.0.1:47831` → port `strata = 47831` detected in the same run;
    config without `common.mounts` → no roles; everything present → empty;
  - init without `--update`, existing file: exact "Updates available" block, file bytes unchanged; nothing available
    → no output about updates; `FromCommon` note on the `host_ports` line;
  - `--update`: roles appended in order, `[host_ports]` appended (with explicit `ollama`) or extended, existing bytes
    preserved, idempotent second run prints `config.toml is up to date`, inline-value refusal prints the blocks,
    read-only `.agents-safe` gives the host hint, added roles print the running-session note;
  - launch hint: printed once after the warnings for `resolution.Degradations`; not printed for the product's absent
    state role; not printed with no degradations.
- [x] Implement; replace the paste-ready block path; update `initUsage` for `--update`.
- [x] Docs: `docs/makefile-reference.md`/`README.md` only if they describe init output; `make check-docs`.
- [x] `make test`, `make lint`; commit `Detect configuration updates and add agents-safe init --update`.

## Validation Gates

- `go vet ./...`, `make test`, `make lint` (0 issues), `make check-docs`.
- Final review: Claude Code Fable and Codex Astra over the plan's commits; findings and responses recorded in
  `docs/reviews/feature-review/2026-12-07-omp-safe-design-review.md` (Configuration Updates section).

## Risks and Constraints

- Text editing of TOML: inline tables and arrays cannot be extended; validation refuses them and the command prints
  the blocks instead.

## Out of Scope

- Automatic updates without a command; a list of declined roles; updating dependency caches of an existing file.

## Progress Notes

- 2026-12-08: plan created; owner chose "detect and suggest `agents-safe init --update`".
- 2026-12-08: Task 1 done (94ffee0), Task 2 done (3ee2271). Final review by Fable and Codex Astra; fixes in 0b81432,
  acb107f, 97238b4. Findings and responses: `docs/reviews/feature-review/2026-12-07-omp-safe-design-review.md`
  (Configuration Updates Review). Gates: `go vet`, `make test`, `make lint`, `make check-docs` pass. Owner action:
  `make test-smoke-go` on a Sysbox host; run `agents-safe init --update` on the host for this worktree.
- 2026-12-08: simplified in 08df012 without a behaviour change; the interfaces above now carry the current names.
- 2026-12-08: 879a8f0 makes a launch without `config.toml` forward the OMP ports `agents-safe init` would write
  (`launchcli.ProposeGeneratedHostPorts` over the in-memory default), so such a launch reports no port gap.
- 2026-12-08: final review of 6164302..08df012 by Fable and Codex Astra; fixes in the commit `Address final review of
  configuration updates and launch gaps`. The port gap is judged on the layered configuration before the
  invocation's overrides (`launcher.ResolvedProjectConfig.Layered`), so `--no-host-ports=false` over
  `common.no_host_ports = true` no longer reports a gap `--update` cannot clear; `ProductGaps` receives the whole
  `launcher.ResolvedProjectConfig`; one predicate (`ompPortSources`) decides for the gap and the proposal whether
  OMP files are read; a config-less `--no-host-ports` launch skips OMP port discovery; `cmd/omp-safe` builds its
  dependencies in a tested `dependencies()`. Findings and responses:
  `.superpowers/sdd/2026-12-08-config-updates-exec-plan/final-all-fix-report.md`.
- 2026-12-09: owner accepted after `make test-smoke-go` and a real host launch passed; moved to `completed/`.
