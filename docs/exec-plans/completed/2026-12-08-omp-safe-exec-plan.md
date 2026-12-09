# Safe OMP Integration Execution Plan

Status: completed

Created: 2026-12-08

Design: [Safe OMP Integration](../../design-docs/omp-safe.md)

Scope:

- `cmd/omp-safe/`, `cmd/agents-safe/` (init output);
- `internal/cli/`, `internal/launchcli/`;
- `internal/launcher/` (`omp.go`, host environment, requests, lifecycle, installation update, fingerprint);
- `internal/launcher/projectenv/`, `internal/launcher/launchplan/`, `internal/launcher/hostmcp/`;
- new `internal/launcher/ompconfig/`;
- `internal/container/` (bootstrap ownership);
- `container/omp-safe-update`, `container/Dockerfile`, `Makefile`, `go.mod`;
- `tests/smoke/`;
- docs listed in Phase 7.

> For agentic workers: use superpowers:subagent-driven-development. Steps use checkbox (`- [x]`) syntax.

## Objective

Add `omp-safe`, a fourth managed product launcher that runs OMP in the project's Sysbox container with an
allowlist of shared host OMP state, a Docker-managed installation updated by `omp-safe update`, OMP as a
fourth host-MCP source, and OMP port discovery in `agents-safe init`, exactly as the design doc states.

## Done Criteria

- `omp-safe` launches the managed OMP binary with `[omp].arguments`; `omp-safe update` installs the latest release.
- A session shares `~/.omp/agent` and `~/.omp/run/session-owners` and nothing else under `~/.omp`.
- `omp-safe` warns when `auth.encrypt` does not resolve to `false`, and when the host uses the XDG layout.
- OMP `mcp.json` and `.mcp.json` loopback endpoints are forwarded under OMP's enable rule.
- `agents-safe init` writes or prints a `[host_ports]` section from OMP configuration, validated like a launch.
- All four products can join each other's containers; the fingerprint schema is 11.
- Design and catalog docs reflect the implementation; the design doc is `Status: Implemented`.

## Current Baseline

- Three products (Codex, Claude, Cline) follow one pattern: `cmd/<product>-safe/main.go` with `cli.Config`,
  `internal/launcher/<product>.go`, a read-only install volume, `container/<product>-safe-update`.
- Host-MCP discovery reads Codex, Claude, Cline (`hostmcp.DiscoverAll`).
- `agents-safe init` writes `common.toml` and `config.toml`; it never writes `[host_ports]`.
- Fingerprint `launchConfigSchemaVersion = 10`.
- `go.yaml.in/yaml/v3` is approved by the owner (2026-12-07) and not yet in `go.mod`.

## Global Constraints

- Branch `omp-integration`. Commit locally; never push. Commit trailer, exactly:
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` and
  `Claude-Session: https://claude.ai/code/session_01CKybgf5nUgTD7jBk23EJrq`.
- Only new dependency: `go.yaml.in/yaml/v3` (Task 4). No other module, no image package.
- `gofmt -w` changed Go files; lines ≤ 120 chars in Go and docs.
- Gates before each commit: `go vet ./...`, `go test` of touched packages, `make test`, and
  `GOLANGCI_LINT_CACHE=/tmp/claude-1000/s/692175189962/scratchpad/lintcache
  XDG_CACHE_HOME=/tmp/claude-1000/s/692175189962/scratchpad/xdg make lint` with 0 issues.
- No credentials in code, tests, fixtures, or output. Discovery output carries addresses only.
- No `python3` on this host; use `node`, `sed`, or `awk` for scripted edits.
- The host has no `sysbox-runc`: Sysbox smoke tests are written and compiled here, run by the owner.
- Fixed names: role `omp_state`; product `omp`; section `[omp]`; volume `agents-safe-omp`; root
  `/opt/agents-safe/omp`; binary `/opt/agents-safe/omp/bin/omp`; updater `/usr/local/bin/omp-safe-update`;
  label `agents-safe.omp-state`; banner qualifier `omp:`.
- `manager.json` content: `{"manager":"agents-safe","name":"omp-safe update"}` (compact JSON, trailing newline).

## Implementation Decisions

- **State path.** `HostEnvironment.OMPAgentDir` is canonical `~/.omp/agent` (absent → ""); the container
  target is `<HostHome>/.omp/agent` (`containerOMPAgentDir`). Host `PI_*` and `OMP_PROFILE` are ignored.
- **XDG rule.** For `XDG_DATA_HOME` then `XDG_STATE_HOME`: set, non-empty after trim, and `<value>/omp` is a
  directory → `OMPAgentDir = ""` and `HostEnvironment.OMPStateUnavailable` =
  `fmt.Sprintf("host OMP keeps its data in the XDG layout (%s/omp exists)", value)`.
- **Absent-role cause.** `cli.ResolvedConfig.AbsentRoleCauses map[projectenv.MountRole]string`; the state-role
  warning prints `DegradationMessage(role) + "; " + cause` when a cause exists.
- **Explicit-role cause.** `launchplan` returns `*launchplan.UnavailableRoleError{Role}` (message unchanged:
  `mount role %q is unavailable in this host default`); `launcher.ResolveProjectConfig` wraps it as
  `fmt.Errorf("%w: %s", err, host.OMPStateUnavailable)` when the role is `omp_state` and a cause exists.
- **Lease bind.** `launchplan.Plan.OMPLeaseDir` (host path) is derived only when `omp_state` is in the config
  roles: source `filepath.Join(filepath.Dir(roleMount.Source), "run", "session-owners")`, target
  `filepath.Join(filepath.Dir(roleMount.Target), "run", "session-owners")`, read-write logical mount without a role.
  Cold create and the persistent restart path materialize `run` and `session-owners` with mode `0700` each
  (create only when missing; reject non-directories and symlinks).
- **Role host paths.** `hostPathForRole` moves to `launchplan.Plan.HostPathForRole(role, containerPath)`;
  `launcher.HostMCPSources(plan launchplan.Plan, hostHome string) hostmcp.Sources` replaces the attempt method.
- **Session environment.** Every exec request adds `XDG_CACHE_HOME=<HostHome>/.cache`. The launcher never sets
  `OMP_DAEMON_TCP`.
- **Bootstrap.** After the home is prepared, bootstrap ensures `<home>/.omp`, `<home>/.omp/run`, `<home>/.cache`,
  `<home>/.cache/omp`: `os.Mkdir(path, 0o755)` when missing, `Lstat` must be a directory (not a symlink), then
  `os.Chown(path, uid, gid)` on that path only.
- **Product warnings hook.** `cli.Config.Warnings func(ResolvedConfig) []string`, printed after degradation
  warnings with the same `"%s: warning: %s"` prefix. `omp-safe` sets it to `launchcli.OMPWarnings`.
- **YAML and dotenv.** New package `internal/launcher/ompconfig` owns every read of OMP's own files: dotenv parsing,
  `auth.encrypt` resolution, and port candidates. It imports `go.yaml.in/yaml/v3`; nothing else does.
- **Dotenv grammar.** Per line: trim; skip empty and `#` lines; strip an `export ` prefix; split at the first `=`;
  key must match `[A-Za-z_][A-Za-z0-9_]*`; a value fully wrapped in matching `"`, `'`, or `` ` `` is unwrapped,
  otherwise an unquoted ` #` starts a comment; values are trimmed. Multi-line values are not supported (the line is
  read as is). First file that sets a key wins.
- **MCP warnings.** `hostmcp.DiscoverAll(sources) (Set, []string, error)`; the launcher prints each warning as
  `warning: %s` on stderr; init folds them into its own warnings.
- **Init entry point.** `launchcli.ProposeOMPHostPorts(in OMPPortInput) (OMPPortProposal, error)` is called twice
  by `cmd/agents-safe`: inside the `local()` provider for a missing `config.toml` (the result is set on
  `config.HostPorts` before encoding), and after `InitializeLazy` for an existing one (the result is printed).
- **Fingerprint.** `launchConfigSchemaVersion = 11` (new volume, role, and lease bind).

## Review Focus

1. A host where `~/.omp` exists but `~/.omp/agent` does not (OMP installed, never run): role absent with the usual
   warning, no lease bind, no materialized directories on the host. Test: Task 2.
2. `~/.omp/run` already exists on the host with mode 0755 and live sockets: the launcher creates only
   `session-owners`, never changes the parent's mode, never touches siblings. Test: Task 2.
3. A `.env` value with surrounding quotes and an inline comment, for example `OLLAMA_HOST="localhost:11500" # gpu`,
   resolves to port 11500. Test: Task 4.
4. `mcp.json` that is valid JSON but has `enabled: "yes"` or `disabledServers` as a string, not a list: the server
   stays active and the launch does not fail. Test: Task 5.
5. `agents-safe init` run twice on a worktree whose `config.toml` already carries the proposed section: the second
   run prints nothing about ports. Test: Task 6.

---

## Phases

### Task 1: Configuration surface for `omp`

Purpose: the typed config, role, and host resolution know OMP, so later tasks can read `omp_state` from a plan.

Status: done

Done when: a host with `~/.omp/agent` yields an `omp_state` default mount, `[omp].arguments` round-trips, and an XDG
host gets a warning or a cause-extended error.

**Files:**
- Modify: `internal/launcher/projectenv/config.go` (role, product, `[omp]` section, overlay, `EncodeCommon`,
  `Validate` loop, role list near line 614)
- Modify: `internal/launcher/launchplan/plan.go` (`degradableRoleOrder` after `RoleClineState`, message,
  `managedRolePolicies`, `UnavailableRoleError`)
- Modify: `internal/launcher/host_environment.go`, `internal/launcher/project_config.go`
- Modify: `internal/cli/cli.go`, `internal/launchcli/launchcli.go`
- Tests: the matching `_test.go` files

**Interfaces — Produces:**
- `projectenv.RoleOMPState MountRole = "omp_state"`, `projectenv.ProductOMP Product = "omp"`,
  `ProjectConfig.OMP ProductConfig \`toml:"omp"\``.
- `launchplan.DegradationMessage(RoleOMPState)` =
  `mount role "omp_state" is omitted; host OMP state is unavailable; using ephemeral state`.
- `type UnavailableRoleError struct{ Role projectenv.MountRole }` with the existing message.
- `launcher.HostEnvironment.OMPAgentDir string`, `.OMPStateUnavailable string`.
- `launcher.containerOMPAgentDir(hostHome string) string` in new `internal/launcher/omp.go`.
- Default mount comment: `Optional: persist host OMP agent state.`
- `cli.ResolvedConfig.AbsentRoleCauses map[projectenv.MountRole]string`; `cli.Config.Warnings
  func(ResolvedConfig) []string`.

- [x] **Step 1: Write failing tests**
  - `TestResolveHostEnvironmentOMPAgentDir`: `~/.omp/agent` present → canonical path; absent → `""`.
  - `TestResolveHostEnvironmentOMPXDG`: `XDG_DATA_HOME=<tmp>/data` with `<tmp>/data/omp` dir →
    `OMPAgentDir == ""`, cause contains `<tmp>/data/omp`; `XDG_STATE_HOME` the same; variable unset while
    `~/.local/share/omp` exists → agent dir kept, no cause.
  - `TestDefaultProjectConfigOMPState`: one `omp_state` entry, target `<home>/.omp/agent`.
  - `TestResolveProjectConfigExplicitOMPStateOnXDGHost`: a `config.toml` listing `omp_state` on an XDG host →
    error matches `mount role "omp_state" is unavailable in this host default: host OMP keeps its data in the XDG
    layout`.
  - `TestResolveOMPStateDegradation`: full snapshot omitting `omp_state` → degradation `omp_state`.
  - `TestProjectConfigOMPArguments`: `[omp] arguments = ["--model","x"]` loads, validates, encodes in
    `EncodeCommon`, and `Product(ProductOMP)` returns it.
  - `TestRunPrintsAbsentRoleCause` and `TestRunPrintsProductWarnings` in `internal/cli`.
- [x] **Step 2: Run** `go test ./internal/launcher/... ./internal/cli/... ./internal/launchcli/...` — FAIL
  (undefined names).
- [x] **Step 3: Implement** per Interfaces and Implementation Decisions. `launchcli.ResolveConfig` fills
  `AbsentRoleCauses[RoleOMPState]` from `host.OMPStateUnavailable`. The validation of host paths
  (`validateHostEnvironment`) lists `{"host OMP agent state", host.OMPAgentDir}`.
- [x] **Step 4: Run** the same tests and `make test` — PASS.
- [x] **Step 5: Commit** `Add omp_state role and [omp] configuration`.

### Task 2: Session wiring (volume, lease bind, environment, fingerprint)

Purpose: every cold session carries the OMP volume and, with `omp_state`, the lease bind; the cache moves out of the
shared agent directory.

Status: done

Done when: Docker create and exec requests carry the new volume, binds, label, and `XDG_CACHE_HOME`; lease
directories are materialized safely on cold create and restart; schema is 11.

**Files:**
- Modify: `internal/launcher/omp.go` (constants), `internal/launcher/docker_requests.go`,
  `internal/launcher/container_lifecycle.go` (cold path near line 93 and restart near line 390),
  `internal/launcher/launch_fingerprint.go`, `internal/launcher/host_mcp.go` (`hostPathForRole` delegation),
  `internal/launcher/launchplan/plan.go`
- Tests: `docker_requests_test.go`, `container_lifecycle_test.go`, `launch_fingerprint_test.go`,
  `launchplan/plan_test.go`

**Interfaces:**
- Consumes: Task 1 role and `containerOMPAgentDir`.
- Produces: `OMPInstallationVolume = "agents-safe-omp"`, `OMPInstallationRoot = "/opt/agents-safe/omp"`,
  `OMPBinaryPath = OMPInstallationRoot + "/bin/omp"`; `launchplan.Plan.OMPLeaseDir string`;
  `func (plan Plan) HostPathForRole(role projectenv.MountRole, containerPath string) (string, bool)`;
  `ompStateLabel = "agents-safe.omp-state"`; `materializeOMPLeaseDir(dir string) error`.

- [x] **Step 1: Write failing tests**
  - `TestResolveOMPLeaseBind`: with `omp_state` the plan has a read-write bind
    `<omp>/run/session-owners` → `<home>/.omp/run/session-owners` and `OMPLeaseDir` set; without the role neither;
    no other `~/.omp` path is mounted.
  - `TestResolveOMPLeaseBindFollowsCanonicalSource`: `~/.omp` a symlink to `<tmp>/real` → source under
    `<tmp>/real/run/session-owners`, target under `<home>/.omp/run`.
  - `TestMaterializeOMPLeaseDir`: creates `run` and `session-owners` with `0700`; an existing `run` with `0755`
    keeps `0755`; a symlink or file at either path → error; an existing sibling file is untouched.
  - `TestColdCreateMaterializesOMPLeaseDir` and `TestRestartMaterializesOMPLeaseDir` (the restart path near
    `container_lifecycle.go:390`).
  - `TestBuildCreateRequestOMP`: volume `agents-safe-omp` read-only at `/opt/agents-safe/omp`; label
    `agents-safe.omp-state` equals `mountRoleLabel(plan, RoleOMPState)`.
  - `TestBuildExecRequestSetsXDGCacheHome`: `XDG_CACHE_HOME=<HostHome>/.cache`; no `OMP_DAEMON_TCP`.
  - `TestLaunchFingerprintSchemaVersion`: 11.
- [x] **Step 2: Run** `go test ./internal/launcher/...` — FAIL.
- [x] **Step 3: Implement.** Add the logical lease mount in `ResolveWithHostHome` beside the launcher-config
  mount. `materializeOMPLeaseDir` creates `filepath.Dir(dir)` then `dir`, each by `os.Mkdir(path, 0o700)` tolerating
  `fs.ErrExist`, then `Lstat` must be a directory. Call it after `materializeLauncherConfigDir` on both paths when
  `plan.OMPLeaseDir != ""`.
- [x] **Step 4: Run** tests and `make test` — PASS.
- [x] **Step 5: Commit** `Mount OMP installation and session leases in managed sessions`.

### Task 3: Installation, updater, launcher binary, bootstrap

Purpose: `omp-safe` and `omp-safe update` exist, the image ships the updater, and bootstrap owns the OMP and cache
parents.

Status: done

Done when: `make build` produces `bin/omp-safe`; `make docker-build` installs OMP into `agents-safe-omp`; the
updater probe in ordinary Docker passes; bootstrap tests pass.

**Files:**
- Create: `cmd/omp-safe/main.go` (+ `main_test.go` mirroring `cmd/cline-safe`), `container/omp-safe-update`
- Modify: `internal/launcher/omp.go` (`OMPCommand`), `internal/launcher/installation_update.go` (`UpdateOMP`),
  `container/Dockerfile` (COPY, `test -x`, `bash -n`, PATH gains `/opt/agents-safe/omp/bin`, read-only comment),
  `Makefile` (binary, volume, `docker-build` update run, `install`, `bash -n`), `internal/container/user_filesystem.go`
- Tests: `cmd/omp-safe/main_test.go`, `internal/launcher/omp_test.go`, `installation_update_test.go`,
  `internal/container/user_filesystem_test.go`

**Interfaces:**
- Consumes: Task 1 (`ProductOMP`, `RoleOMPState`, `cli.Config.Warnings`), Task 2 constants.
- Produces: `launcher.OMPCommand(configuredArgs, invocationArgs []string) []string` (binary, then configured, then
  invocation; no default flags); `launcher.UpdateOMP(ctx, image string, stdout, stderr io.Writer) error`.
  `cmd/omp-safe` sets `Warnings: launchcli.OMPWarnings` (Task 4 defines it; until then leave the field unset and
  Task 4 wires it).

- [x] **Step 1: Write failing tests**
  - `TestOMPCommand`: `OMPCommand(["--model","a"], ["-p","hi"])` ==
    `["/opt/agents-safe/omp/bin/omp","--model","a","-p","hi"]`; empty inputs → binary only.
  - `TestUpdateOMPRunsUpdater`: entrypoint `/usr/local/bin/omp-safe-update`, volume `agents-safe-omp` writable at
    `/opt/agents-safe/omp`.
  - `cmd/omp-safe` tests copied from `cmd/cline-safe/main_test.go` semantics: `update` dispatched before discovery,
    `-- update` launches, usage text names OMP.
  - `TestPrepareContainerUserFilesystemOwnsOMPAndCacheParents`: the four paths exist, owned by host UID/GID (use
    the existing test's chown seam or run as current user), mode of pre-existing paths unchanged; a symlink at
    `<home>/.cache` → error; a file `<home>/.cache/omp/x` inside stays untouched (non-recursive).
- [x] **Step 2: Run** the package tests — FAIL.
- [x] **Step 3: Implement.** The updater follows design §4 steps 1–6 in order, in the style of
  `container/cline-safe-update` (`set -euo pipefail`, `umask 022`, temp `HOME`, unique staging name, `trap`):
  - API: `https://api.github.com/repos/can1357/oh-my-pi/releases/latest`; tag `.tag_name`; asset
    `.assets[] | select(.name == "omp-linux-<x64|arm64>")`; digest `.digest` must start with `sha256:`;
    download `.browser_download_url`.
  - `manager.json` is written first via a temp file and `mv -f` when its bytes differ.
  - Same-version check: `"$installed" --version` output with the `omp/` prefix removed equals the tag without `v`.
  - Messages: `OMP <version> is already installed`, `Installed OMP <version>`, errors prefixed `omp-safe-update:`.
- [x] **Step 4: Run** tests, `make test`, `make build`, `bash -n container/omp-safe-update`; then the probe:
  `make docker-build` and `docker run --rm --entrypoint /opt/agents-safe/omp/bin/omp -v agents-safe-omp:/opt/agents-safe/omp:ro <image> --version`
  prints `omp/<version>`; a second updater run prints `already installed`; corrupt `manager.json` in a scratch
  volume is repaired without a download. Record the commands and output in the task report.
- [x] **Step 5: Commit** `Add omp-safe launcher and managed OMP installation`.

### Task 4: `ompconfig` package and the credential warning

Purpose: one parser for OMP's YAML and dotenv files; `omp-safe` warns about keyring-sealed credentials.

Status: done

Done when: `auth.encrypt` resolves by OMP's rule and `omp-safe` prints the warning only when it is not `false`.

**Files:**
- Create: `internal/launcher/ompconfig/dotenv.go`, `auth.go` (+ tests)
- Create: `internal/launchcli/omp.go` (+ test)
- Modify: `go.mod`, `go.sum` (`go get go.yaml.in/yaml/v3@latest`), `cmd/omp-safe/main.go` (wire `Warnings`)

**Interfaces — Produces:**
- `ompconfig.ReadDotEnv(path string) (map[string]string, error)` — missing file → empty map, nil error.
- `ompconfig.AuthEncryptDisabled(agentDir string, lookupEnv func(string) (string, bool)) bool`.
- `ompconfig.CredentialWarning` (const) =
  `credentials that OMP sealed in the OS keyring are not readable in the session; set auth.encrypt: false in
  ~/.omp/agent/config.yml and start host OMP once` (one line).
- `launchcli.OMPWarnings(resolved cli.ResolvedConfig) []string` — empty when the plan has no `omp_state`;
  host agent dir from `resolved.Plan.HostPathForRole(RoleOMPState, <HostHome>/.omp/agent)`.

- [x] **Step 1: Write failing tests** (`TestAuthEncryptDisabled`, table):
  `config.yml` `auth: {encrypt: false}` → true; flat `"auth.encrypt": false` → true; `true` → false; key missing →
  false; file missing → false; unparsable → false; `encrypt: "false"` (string) → false; only `config.yaml` with
  `false` → true; both files, `config.yml` without key and `config.yaml` with `false` → false (yml wins when it
  exists); `OMP_AUTH_ENCRYPT=false` in env over `true` in file → true; `OMP_AUTH_ENCRYPT=true` in env over `false`
  in file → false; `OMP_AUTH_ENCRYPT=0` in `~/.omp/agent/.env` → true; a non-empty env value follows OMP's
  `parseFlag` (v19.4.9 `packages/utils/src/env.ts`): exactly `1`, `y`, `Y`, `true`, `TRUE`, `yes`, `YES`, `on`,
  `ON` mean "encrypt" (not disabled); every other non-empty value, `True` and `off` included, means disabled; an
  empty value falls through to the files. Process environment wins over `~/.omp/agent/.env`.
  `TestReadDotEnv` covers the grammar in Implementation Decisions and Review Focus 3.
  `TestOMPWarnings`: no role → none; role + `false` → none; role + missing → `[CredentialWarning]`.
- [x] **Step 2: Run** `go test ./internal/launcher/ompconfig/... ./internal/launchcli/...` — FAIL.
- [x] **Step 3: Implement.** Config lookup mirrors OMP's `readDottedValue`: the nested path first; when a
  segment is missing, the flat key `"auth.encrypt"` at the top level. Wire `Warnings: launchcli.OMPWarnings` in `cmd/omp-safe/main.go`.
- [x] **Step 4: Run** tests, `make test`, `make lint` — PASS.
- [x] **Step 5: Commit** `Warn when OMP credentials are sealed in the host keyring`.

### Task 5: OMP as a host-MCP source

Purpose: endpoints in OMP's user MCP files reach a session like Codex, Claude, and Cline endpoints.

Status: done

Done when: `hostmcp.DiscoverAll` includes `omp:<server>` endpoints under OMP's enable rule and returns warnings.

**Files:**
- Create: `internal/launcher/hostmcp/omp.go` (+ `omp_test.go`)
- Modify: `internal/launcher/hostmcp/discovery.go` (`Sources.OMPAgentDir`, `DiscoverAll` signature, package doc),
  `internal/launcher/host_mcp.go` (`HostMCPSources`, warning printing)

**Interfaces — Produces:**
- `hostmcp.Sources.OMPAgentDir string`; `hostmcp.DiscoverAll(sources Sources) (Set, []string, error)`.
- `launcher.HostMCPSources(plan launchplan.Plan, hostHome string) hostmcp.Sources`.

- [x] **Step 1: Write failing tests**
  - both files contribute; a server only in `.mcp.json` is forwarded; `disabledServers`/`enabledServers` in
    `.mcp.json` are ignored;
  - `enabled`: `true`, `false`, `"TRUE"`, `"1"`, `"False"`, `"0"`, `"yes"` (active), `2` (active), `null`
    (active); `enabled:false` + `enabledServers` lists it → active; `disabledServers` beats `enabledServers`;
  - `disabledServers` as a string, not a list → ignored, no error (Review Focus 4);
  - `type`: `http`, `sse`, absent → eligible; `stdio` with a `url` → skipped;
  - URL with `${PORT}` → not forwarded, one warning naming the file and server, no error;
  - names `omp:<server>`; deduplication with a Codex endpoint at the same address;
  - unparsable `mcp.json` → error; missing files → empty.
- [x] **Step 2: Run** `go test ./internal/launcher/hostmcp/...` — FAIL.
- [x] **Step 3: Implement.** Decode `enabled`, `disabledServers`, `enabledServers` as `json.RawMessage` and
  interpret them leniently; reuse `selectRemoteEndpoint`. `HostMCPSources` maps `omp_state` through
  `plan.HostPathForRole(RoleOMPState, containerOMPAgentDir(hostHome))`.
- [x] **Step 4: Run** tests, `make test` — PASS.
- [x] **Step 5: Commit** `Forward loopback MCP endpoints from OMP configuration`.

### Task 6: OMP port discovery in `agents-safe init`

Purpose: init proposes `[host_ports]` entries from OMP configuration and never proposes one that fails the next
launch.

Status: done

Done when: design §6 behaviour holds for both the missing and the present `config.toml`.

**Files:**
- Create: `internal/launcher/ompconfig/ports.go` (+ test), `internal/launchcli/omp_ports.go` (+ test)
- Modify: `internal/launcher/projectenv/config.go` (`EncodeLocal` gains `HostPorts map[string]int
  \`toml:"host_ports,omitempty"\``; `HostPortsOrigin`), `cmd/agents-safe/main.go` (+ test)

**Interfaces — Produces:**
- `ompconfig.PortCandidate{Name string; Host string; Port int; Source string}` (Source: display path such as
  `~/.omp/agent/models.yml` or `.env`).
- `ompconfig.ReadPortCandidates(agentDir, worktreeRoot string) (candidates []PortCandidate, warnings []string)`.
- `projectenv.HostPortsOrigin(projectRoot string) (string, error)` → `"config.toml"`, `"common.toml"`, or `""`.
- `launchcli.OMPPortInput{Project gitproject.Project; Host launcher.HostEnvironment; Defaults, Config
  projectenv.ProjectConfig; LookupEnv func(string) (string, bool)}`.
- `launchcli.OMPPortProposal{Section map[string]int; Added []ompconfig.PortCandidate; Warnings []string;
  Skipped string; FromCommon bool}` — `Section` nil when nothing is new.
- `launchcli.ProposeOMPHostPorts(in OMPPortInput) (OMPPortProposal, error)`.

Algorithm of `ProposeOMPHostPorts` (order matters):
1. `launchplan.ResolveWithHostHome(project, defaults, config, host.HomeDir)`; error → `Skipped` with the error text.
2. No `omp_state` in the plan → `Skipped = "OMP state is not shared with sessions"`; read no OMP file.
3. `config.Common.NoHostPorts` or `!plan.HostMCPChannel` → `Skipped` naming the cause.
4. `hostmcp.DiscoverAll(launcher.HostMCPSources(plan, host.HomeDir))`; error → `Skipped` naming the file error.
5. Effective set: `projectenv.ResolveHostPorts(config)`; when built-in and it collides with the MCP union under
   `hostmcp.Merge`, the effective set is empty.
6. `hostmcp.ChannelAvailable(lookupEnv, launcher.ProjectKey(os.Getuid(), project.WorktreeRoot), merged)`; error →
   `Skipped` naming the cause.
7. Candidates from `ompconfig.ReadPortCandidates`. Skip a port already in the effective set. Accept when
   `hostmcp.Merge(mcp, effective, accepted, PortEndpoint(name, port))` succeeds. On `*hostmcp.CollisionError`: skip
   silently when the MCP union holds an endpoint at the candidate's own host and port; otherwise add the warning
   `OMP port <name> (<host:port> in <source>) collides with MCP endpoint <mcp address>; not proposed`.
8. `Section` = effective entries (built-in included as explicit `ollama`) + accepted; nil when nothing accepted.
   `FromCommon` = `HostPortsOrigin == "common.toml"`.

`ReadPortCandidates` rules: design §6 "Sources" and "Candidates" verbatim — `models.yml` else `models.yaml`;
providers in file order (use `yaml.Node` to keep order), `baseUrl` then `models[].baseUrl`; then the ten variables in
the listed order from `ReadDotEnv(<worktree>/.env)` then `ReadDotEnv(<agentDir>/.env)`; `OLLAMA_HOST` normalized like
OMP's `normalizeOllamaHostEnv` (bare `host:port`, `:port` → `127.0.0.1`, http default port 11434); a value starting
with `!` or containing `$` is ignored; hosts `localhost`, `127.0.0.1`, `::1` eligible; other `127.x` addresses → warning
`<source>: <address> is a loopback address [host_ports] does not serve; not proposed`; default port by scheme
(80/443) when absent; name sanitizing and `_2`, `_3` suffixes; unparsable YAML → warning naming the file.

Output in `cmd/agents-safe` (stdout unless noted):
- missing `config.toml`, ports added: `Host ports from OMP configuration: <name> = <port> (<source>), ...`
- present `config.toml`, `Section` non-nil:
  `OMP configuration names host ports that this worktree does not forward.` then
  `Replace the [host_ports] section of .agents-safe/config.toml with:` (or, with `FromCommon`,
  `Add this section to .agents-safe/config.toml; it replaces the common.toml [host_ports] section, so every launch
  warns about the override and ports added to common.toml later must be copied here:`), a blank line, and the
  section encoded with `toml`.
- `Skipped`: `OMP host port discovery skipped: <reason>`.
- warnings on stderr as `agents-safe init: warning: <text>`.

- [x] **Step 1: Write failing tests** — the design's "Init discovery tests" list, plus:
  `TestProposeCandidateSpellingsAgainstLocalhostMCP` (`localhost`, `127.0.0.1`, `::1` candidates with an MCP
  endpoint at `localhost:P` → all proposed); `TestProposeCandidateSameLiteralAsMCP` (silent skip);
  `TestProposeCandidateDifferentLiteralFromMCP` (warning); `TestProposeNoOMPState` (no file read: point the agent
  dir at an unreadable path and expect no warning); `TestInitTwiceIsQuiet` (Review Focus 5); a launch-merge check
  that `hostmcp.PlanGrowth` admits each proposed `localhost:P` entry into a live session whose MCP set holds
  `localhost:P`; `TestEncodeLocalHostPorts`.
- [x] **Step 2: Run** `go test ./internal/launcher/ompconfig/... ./internal/launchcli/... ./cmd/agents-safe/...`
  — FAIL.
- [x] **Step 3: Implement** per Interfaces and Algorithm.
- [x] **Step 4: Run** tests, `make test`, `make lint` — PASS.
- [x] **Step 5: Commit** `Propose host ports from OMP configuration in agents-safe init`.

### Task 7: Smoke tests and documentation

Purpose: Sysbox coverage exists for the owner to run, and docs match the code.

Status: done

Done when: smoke tests compile; `make check-docs` passes; every statement listed in design §6 "Statements of other
documents" is updated.

**Files:**
- Create: `tests/smoke/sysbox_omp_test.go` (mirror `sysbox_cline_test.go`)
- Modify: `docs/design-docs/omp-safe.md` (`Status: Implemented`), `docs/design-docs/host-port-forwarding.md`,
  `docs/design-docs/project-launcher-configuration.md`, `docs/design-docs/host-mcp-forwarding.md` (fourth source),
  `docs/design-docs/agents-safe.md` (volumes, products), `ARCHITECTURE.md` (`cmd/omp-safe`,
  `internal/launcher/ompconfig`), `docs/dependencies.md` (`go.yaml.in/yaml/v3`, approved 2026-12-07),
  `docs/makefile-reference.md`, `README.md` (product list), `docs/exec-plans/index.md`

- [x] **Step 1: Smoke tests** (design Test Plan, Sysbox bullet): state round-trip through `~/.omp/agent`;
  installation read-only; `omp update` in a session answers with the manager message; no host `~/.omp/run/daemon`
  path visible in the container; a host lease file locked by `flock` is seen as locked in the container.
- [x] **Step 2: Run** `cd tests/smoke && go vet ./...` — compiles.
- [x] **Step 3: Docs.** Update each file; run `make check-docs`.
- [x] **Step 4: Commit** `Document OMP integration and add Sysbox smoke tests`.

## Validation Gates

- `go vet ./...` and `make test`: pass after every task.
- `make lint` (with the cache variables above): 0 issues.
- `make build`: produces `bin/omp-safe`.
- `bash -n container/omp-safe-update`: passes.
- Updater probe (Task 3 Step 4): output recorded in the task report.
- `cd tests/smoke && go vet ./...`: passes; Sysbox smoke run: owner.
- `make check-docs`: passes.
- Final review: Claude Code Fable and Codex Astra on the whole branch; findings recorded in
  `docs/reviews/feature-review/2026-12-07-omp-safe-design-review.md` (implementation section) with responses.

## Risks and Constraints

- GitHub's unauthenticated API limit (60 requests per hour) applies to `omp-safe update`; acceptable for a manual
  command.
- The `digest` field on release assets is GitHub's; a release without it fails the update by design.
- OMP may change its `--version` format or `manager.json` lookup; the probe in Task 3 catches the first.

## Out of Scope

- Everything under "Boundaries and Non-Goals" in the design.
- Reading OMP configuration at launch for ports (design rejects it).

## Progress Notes

- 2026-12-08: plan created after design approval.
- 2026-12-08: Tasks 1–7 implemented and task-reviewed (commits 4c63f13..387dda3); fix rounds on Tasks 2, 3, 6, 7.
- 2026-12-08: final whole-branch review by Claude Code Fable (APPROVE WITH CHANGES) and Codex Astra (REQUEST CHANGES);
  one fix wave (5980506..89c1a09) addressed the cross-file MCP override lists, the lease root under a symlinked agent
  directory, owner-doc drift, the `${` warning scope, empty `.env` values, bootstrap ownership on read-only binds,
  XDG variables from OMP `.env` files, and a daemon-starting isolation smoke test. Findings and responses:
  `docs/reviews/feature-review/2026-12-07-omp-safe-design-review.md`.
- Sysbox smoke tests (`tests/smoke/sysbox_omp_test.go`) compile here; the owner runs them (no `sysbox-runc` on the
  implementation host).
- 2026-12-08: owner request: the init skip line is printed only when the skip hid an OMP port the worktree does not
  forward; silent without OMP state and when forwarding is turned off (61d3846; design §6 updated).
- 2026-12-09: owner accepted after `make test-smoke-go` and a real host launch passed; moved to `completed/`.
