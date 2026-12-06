# Exec Plan: cline-safe with Host Ollama

- Status: completed
- Created: 2026-10-28
- Design: `docs/design-docs/cline-safe.md`
- Scope:
  - code: `cmd/cline-safe/`, `internal/cli/`, `internal/launchcli/`, `internal/launcher/`,
    `internal/launcher/projectenv/`, `internal/launcher/launchplan/`, `internal/launcher/hostmcp/`
  - container: `container/cline-safe-update`, `container/Dockerfile`, `Makefile`
  - tests: package tests above, `tests/smoke/`
  - docs: `docs/design-docs/` (cline-safe, host-mcp-forwarding, project-launcher-configuration, agents-safe),
    `ARCHITECTURE.md`, `README.md`, `docs/makefile-reference.md`, `docs/testing.md`

## Objective

Add a `cline-safe` launcher that runs the managed Cline CLI in the shared project container, with host `~/.cline`
state, Cline's loopback MCP servers, and a per-product, explicitly configured forward of host Ollama. Reuse of a
session container becomes asymmetric for the Ollama forward only.

## Done Criteria

- `cline-safe -- --version` runs `/opt/agents-safe/cline/bin/cline` from the read-only `agents-safe-cline` volume.
- `cline-safe update` and `make docker-build` install Cline without Git, Sysbox, or `npm`.
- Host `~/.cline` is mounted read-write at the same path; absent state warns and runs ephemeral.
- A container-local hub discovery path keeps container hub files out of host `~/.cline`.
- `[ollama]`, `[cline]`, and every product's `ollama_enabled` resolve as the design's resolution order states.
- `--ollama-enabled[=BOOL]` is accepted by `codex-safe`, `claude-safe`, `cline-safe`, and `agents-safe`.
- A requested loopback Ollama URL is reachable at the same address inside the container.
- A container with the forward serves every product; one without it refuses a requesting launch with a hint.
- Loopback MCP servers from `cline_mcp_settings.json` join the host-MCP union as `cline:<name>`.
- `make test`, `make lint`, `make check-docs`, and `make docker-build` pass.
- `make test-smoke-go` passes on this host, or the Sysbox blocker is reported explicitly.

## Current Baseline

- `codex-safe` and `claude-safe` share `internal/cli.Run`; each product has a `cmd/<product>-safe/main.go` with an
  `update` dispatch, an `internal/launcher/<product>.go` argv builder, and an `<product>_update.go` request.
- Product state is a typed optional mount role resolved in `host_environment.go` and `project_config.go`.
- Host MCP: `planHostMCP` builds one `hostmcp.Set`; the same set drives the fingerprint, relay, channel, labels,
  env, and banner. Reuse recreates a dead sidecar from the current launch's set; only a forced restart reads the
  recorded `agents-safe.host-mcp` label.
- Fingerprint schema version is `8`.
- Cline 3.0.74 facts checked on the host binary:
  - npm wrapper `cline` pins `@cline/cli-linux-{x64,arm64}` in `optionalDependencies`;
  - the platform package carries one compiled `bin/cline` (Bun embedded);
  - `CLINE_HUB_DISCOVERY_PATH` overrides the hub discovery file path;
  - `CLINE_MCP_SETTINGS_PATH` defaults to `<data dir>/settings/cline_mcp_settings.json`;
  - Cline itself passes `CLINE_NO_AUTO_UPDATE=1` to hub children.

## Implementation Decisions

- Mount role name: `cline_state`; constant `projectenv.RoleClineState`.
- Product identity: `projectenv.Product` with `codex`, `claude`, `cline`, `agents`; `cli.Config.Product` names it.
- Ollama request shape: `launchplan.Options.OllamaURL string`; empty means "not requested".
- Resolution helper: `projectenv.ResolveOllamaRequest(config ProjectConfig, product Product, override *bool)
  (url string, requested bool)`; CLI override, then mode, then the product key.
- Defaults live in `DefaultProjectConfig`: `Ollama.Mode = auto`, `Ollama.URL = http://127.0.0.1:11434`,
  `Cline.OllamaEnabled = true`, every other product `false`. `LoadLayers` validates the base before overlays, so the
  defaults ship in the same task as validation.
- URL validation: parse, `http`/`https`, non-empty host, and a port in `1..65535` checked before loopback selection.
- `--no-host-mcp` gates MCP discovery only; Ollama selection runs independently and joins the relay union.
- Cline MCP source path: translate the fixed container target `<home>/.cline/data/settings/cline_mcp_settings.json`
  through the physical bind that carries `cline_state`, because normalization may absorb the role into an ancestor.
- Channel role: a requested forward needs the `host_mcp_channel` role; when it is omitted, the launch warns and
  forwards nothing.
- Fingerprint: hashes only MCP endpoints; schema version `9` (new volume, new role).
- Labels: `agents-safe.host-mcp` records the full relay set (MCP ∪ Ollama); new `agents-safe.ollama` records the
  Ollama address or `absent`; new diagnostic `agents-safe.cline-home`.
- Reuse and restart: always rebuild the sidecar from the recorded `agents-safe.host-mcp` set, never from the current
  launch. The "current set is empty" fast paths in `reuseHostMCP` and `reuseHostMCPAfterWait` are replaced by a
  check of the recorded set.
- Ollama mismatch: a separate predicate `ollamaMismatch(inspection)`. Admission (`validateRunningFingerprint`)
  rejects either mismatch; `--force-exec` bypasses either. Only a real hash mismatch keeps the existing forced
  path that skips host-MCP reconciliation.
- Hub path: `CLINE_HUB_DISCOVERY_PATH=<home>/.local/state/agents-safe/cline-hub/production.json` per exec; `<home>`
  is container-local because only `~/.cline` is mounted under it.
- DB path (owner decision after Phase 0): `CLINE_DB_DATA_DIR=<home>/.cline/data/agents-safe/<project-key>/db` per
  exec, using `ProjectKey(uid, projectRoot)`.
- `CLINE_NO_AUTO_UPDATE=1`: an image `ENV`, next to `DISABLE_AUTOUPDATER`.
- Updater: bash, `curl` + `jq` + `sha512sum` + `tar`, all already in the image; no new package.
- Commits: none unless the owner asks.

## Phases

### Phase 0: Cline Behavior Probe
Purpose: Confirm the Cline facts the design depends on, in ordinary Docker, before any repository change.
Status: done
Done when: the probe shows a self-contained binary and hub files only under the overridden path.

1. In a scratch dir, fetch `cline` metadata, then the `@cline/cli-linux-<arch>` tarball at the pinned version; check
   `dist.integrity`.
2. Run the extracted binary in `agents-safe-mvp:local` as a non-root user with a scratch `~/.cline` bind:
   `--version`, then a hub-starting command (`cline hub ensure --json` or the first command that writes the record).
3. Repeat with `CLINE_HUB_DISCOVERY_PATH` set to a container-local path; list hub files in the bound `~/.cline`.
4. If the binary needs Node or `npm`, or hub files remain under `~/.cline`, stop and apply the design's stated
   fallback (tmpfs over the hub dir) or return to design; record the outcome in Progress Notes.

### Phase 1: Typed Configuration
Purpose: Make `[ollama]`, `[cline]`, `ollama_enabled`, and `cline_state` parse, validate, overlay, and encode.
Status: done
Done when: `go test ./internal/launcher/projectenv` covers every new key and the generated `common.toml` shape.

1. `projectenv/config.go`: add `OllamaMode` (`on|off|auto`), `OllamaConfig{Mode, URL}`, `ClineConfig{Arguments,
   OllamaEnabled}`, `OllamaEnabled bool` on `CodexConfig`, `ClaudeConfig`, `AgentsConfig`; overlays with pointers;
   `Product`; `RoleClineState`; `supportedRole`; `cloneConfig`; `EncodeCommon` writes `[ollama]` and `[cline]`.
2. `Validate`: unknown mode fails; `ollama.url` must parse with `http`/`https`, non-empty host, and an explicit or
   scheme-default port in range for every host; `cline.arguments` uses the argv rule.
3. Add `ResolveOllamaRequest`.
4. Tests: `TestOllamaModeValidation`, `TestOllamaURLValidation`, `TestClineSectionOverlay`,
   `TestEncodeCommonIncludesOllamaAndCline`, `TestResolveOllamaRequest` as a table over override × mode × key.
   - `TestOllamaURLValidation` rows: `http://192.168.1.10:70000` and `:0` fail.
   - Required rows: CLI override beats `mode = "off"`; `auto` with no keys uses the default for each product.
   - Required rows: `auto` with `[codex].ollama_enabled = true` requests for codex only.
   - Required rows: `off` without an override never requests.

### Phase 2: Cline State and Launch Plan
Purpose: Resolve host `~/.cline` as an optional degradable role, like Claude state.
Status: done
Done when: resolver tests prove present, absent, and snapshot-omitted `cline_state` behave as designed.

1. `host_environment.go`: `HostEnvironment.ClineHome`, resolved with `canonicalOptionalDirectory(~/.cline)`.
2. `project_config.go`: emit the `cline_state` mount (target `<home>/.cline`); `DefaultClineHomeSet`;
   Ollama and per-product defaults from Implementation Decisions; validate the new path.
3. `launchplan/plan.go`: policy, degradable order, `DegradationMessage`, `AppendClineHomeAbsentDegradation`.
4. `cli.ResolvedConfig`: `ClineArguments`, `DefaultClineHomeSet`, `ProjectConfig` (for Ollama resolution);
   `cli.Config.WarnWhenClineHomeAbsent`; wire in `launchcli.ResolveConfig`.
5. Tests: `TestResolveHostEnvironmentClineHome`, `TestProjectConfigClineStateDegradation` (full snapshot without the
   role warns, does not widen), a `printDegradationWarnings` case, and `TestResolveExistingConfigWithoutNewSections`
   (old `common.toml` + `config.toml` resolve with the Ollama defaults).

### Phase 3: Host-MCP Sources and Ollama Endpoint
Purpose: Add Cline as an MCP source and parse the Ollama URL with the existing loopback rules.
Status: done
Done when: `go test ./internal/launcher/hostmcp` covers Cline JSON and Ollama endpoint selection.

1. `hostmcp/discovery.go`: `Sources.ClineMCPSettings`; `discoverCline(path)` reads `mcpServers.<name>.url` and
   skips `disabled: true`; names `cline:<name>`; absent file is empty; bad JSON fails.
2. `hostmcp`: `OllamaEndpoint(rawURL string) (Endpoint, bool, error)` (name `ollama`; non-loopback → not selected);
   export `Merge(sets ...Set) (Set, error)`.
3. Tests: `TestDiscoverAllIncludesCline`, `TestDiscoverClineDisabledAndStdio`, `TestDiscoverClineMalformed`,
   `TestOllamaEndpoint` (127.0.0.1 default, localhost, LAN host, missing port, bad port),
   `TestMergeOllamaCollision` (`localhost:11434` vs MCP `127.0.0.1:11434` collides).

### Phase 4: Launcher Forwarding and Asymmetric Reuse
Purpose: Forward the requested Ollama endpoint and apply the asymmetric reuse rule at every reuse site.
Status: done
Done when: launcher unit tests pass for create, reuse, restart, and `--force-exec` with and without the forward.

1. `launchAttempt`: `ollama hostmcp.Endpoint`, `ollamaRequested bool`; `hostMCPPlan` keeps `mcp` (fingerprint) and
   `set` (relay). `planHostMCP`: `noHostMCP` skips only MCP discovery; Ollama is selected separately and merged;
   an omitted channel role warns and forwards nothing; the Cline source path is translated through the bind.
2. `launch_fingerprint.go`: schema `9`; pass only the MCP set.
3. `docker_requests.go`: `agents-safe.ollama` and `agents-safe.cline-home` labels; `agents-safe-cline` read-only
   volume; exec env `CLINE_HUB_DISCOVERY_PATH` and `CLINE_DB_DATA_DIR`.
4. `container_lifecycle.go`: add `ollamaMismatch`; `validateRunningFingerprint` rejects it with an error naming the
   endpoint and suggesting `[ollama] mode = "on"`; `--force-exec` bypasses it with a warning but keeps reconciliation.
5. `host_mcp.go`: `reuseHostMCP`, `reuseHostMCPAfterWait`, and `prepareHostMCPRestart` parse the recorded set first
   and rebuild from it; remove the current-set-empty fast paths; banner adds
   `Forwarding host Ollama endpoint: <addr>` when requested.
6. Tests in `docker_requests_test.go`, `launcher_test.go`/`host_mcp_test.go`:
   - `TestOllamaForwardCreatesRelayWithoutMCP`;
   - `TestReuseContainerWithOllamaWhenNotRequested`;
   - `TestRejectReuseWithoutOllamaWhenRequested` (error text contains the address and `mode = "on"`);
   - `TestForceExecWithoutOllama`;
   - `TestForceExecOllamaOnlyMismatchRestoresDeadMCPSidecar`;
   - `TestReuseRestoresDeadOllamaSidecarForNonRequestingLaunch` (direct reuse);
   - `TestCreateRaceAdoptsOllamaWinnerAndCleansOnlyCandidate`;
   - `TestNoHostMCPStillForwardsOllama` (malformed product MCP config is not read);
   - `TestClineMCPSourceThroughAbsorbedBind`;
   - `TestRestartRebuildsRelayFromRecordedSet`;
   - `TestFingerprintIgnoresOllama`;
   - `TestExecSetsClineHubAndDatabasePaths`.

### Phase 5: cline-safe Command and Installation
Purpose: Ship the public command, `--ollama-enabled`, and the volume updater.
Status: done
Done when: command tests pass and `make docker-build` installs a runnable Cline into `agents-safe-cline`.

1. `internal/cli/cli.go`: `--ollama-enabled` flag on every launcher; after resolution set `Options.OllamaURL` via
   `ResolveOllamaRequest(resolved.ProjectConfig, cfg.Product, override)`; `Product` on each existing command config.
2. `internal/launcher/cline.go`: `ClineInstallationVolume`, `ClineInstallationRoot`, `ClineBinaryPath`,
   `ClineCommand(configured, invocation []string) []string`; `cline_update.go`: `UpdateCline`.
3. `cmd/cline-safe/main.go` and `main_test.go`, mirroring `cmd/claude-safe/`.
4. `container/cline-safe-update`: resolve latest, pinned platform version, integrity check, staged atomic replace.
5. `container/Dockerfile`: copy and syntax-check the updater, `PATH` entry, `ENV CLINE_NO_AUTO_UPDATE=1`.
6. `Makefile`: build, install, and `docker-build` volume init for `cline-safe`.
7. Tests: `TestClineCommand`, cline-safe update dispatch and usage, `TestRunOllamaEnabledFlag` in `internal/cli`.

### Phase 6: Real Boundary and Documentation
Purpose: Prove the Sysbox boundary and bring durable docs in line with the implementation.
Status: done
Done when: smoke tests pass (or the blocker is reported) and `make check-docs` passes.

1. `tests/smoke/sysbox_cline_test.go`:
   - `cline-safe --version` from the read-only volume;
   - `~/.cline` round-trip;
   - no hub discovery or lock files appear under host `~/.cline`, and hub databases land under
     `~/.cline/data/agents-safe/<project-key>/db`;
   - a stub HTTP server on a random host loopback port, configured as `[ollama].url`, answers inside the container;
   - `cline-safe` joining a held `agents-safe` session without the forward is refused, and succeeds with
     `mode = "on"`.
2. Update `cline-safe.md` (Status: Implemented), `host-mcp-forwarding.md`, `project-launcher-configuration.md`,
   `agents-safe.md`, `ARCHITECTURE.md`, `README.md`, `docs/makefile-reference.md`, `docs/testing.md`.

## Validation Gates

- `gofmt -l cmd internal tests` prints nothing.
- `go test ./internal/launcher/projectenv ./internal/launcher/hostmcp ./internal/launcher ./internal/cli
  ./cmd/cline-safe` passes.
- `make test` passes.
- `make lint` passes.
- `bash -n container/cline-safe-update` passes.
- `make docker-build` passes and `docker run --rm -v agents-safe-cline:/opt/agents-safe/cline:ro
  --entrypoint /opt/agents-safe/cline/bin/cline agents-safe-mvp:local --version` prints a version.
- A disposable-volume run with a corrupted expected integrity exits non-zero and leaves `bin/cline` unchanged.
- `make test-smoke-go` passes on this host, or the Sysbox blocker is reported.
- `make check-docs` passes.

## Risks and Constraints

- Cline's hub, update, and package layout are undocumented internals; Phase 0 gates the rest of the plan.
- The schema bump makes every running or stopped managed container incompatible once.
- Rebuilding the sidecar from the recorded label changes the reuse path for every product; MCP-only reuse must stay
  covered by the existing host-MCP tests.
- Existing `config.toml` files with a full mount snapshot run Cline ephemeral until the owner adds `cline_state`.

## Out of Scope

- Live addition of forwards to a running session.
- Discovering the Ollama URL from Cline or any other product config.
- Host `CLINE_DIR`, Cline `--worktree`, and hub lifetime leases.

## Progress Notes

- 2026-10-28: plan created from the approved design.
- 2026-10-28: Codex plan review (request changes, 6 findings) applied: separate Ollama mismatch predicate, recorded-set
  recovery, Ollama defaults, `--no-host-mcp` split, port validation, bind-translated Cline MCP path.
- 2026-10-28: Phase 0 probe (Cline 3.0.74, ordinary Docker, uid 1000):
  - platform tarball integrity matches `dist.integrity`; the binary runs `--version` without Node;
  - `CLINE_HUB_DISCOVERY_PATH` moves `production.json`, its `.instance.lock`, and lock journal container-local;
  - hub databases still land in `~/.cline/data/db/` (`hub-runs-hub-production.db`, `hub-events-…`, `cron.db`);
  - the hub store runs `UPDATE hub_runs SET state = 'interrupted' WHERE state = 'running'`, so a second hub on the
    shared directory would interrupt host runs; only `CLINE_DB_DATA_DIR` relocates these files;
  - owner chose per-project persistent databases; design section 3 updated.
- 2026-10-28: implementation complete. Deviations: `--ollama-enabled` and `ResolvedConfig.ProjectConfig` landed in
  Phase 2; post-wait reuse always re-inspects (three scripted tests gained that call); the updater honors an
  `AGENTS_SAFE_NPM_REGISTRY` mirror override used by the integrity-failure gate; no commits were made.
- 2026-10-28: validation: `make test`, `make lint` (0 issues), `make check-docs`, `make docker-build` (Cline 3.0.74),
  integrity-failure probe (exit 1, binary unchanged), full Sysbox smoke 26 pass / 1 credential-gated skip.
- 2026-10-28: final review (ready with fixes): fixed the stopped-persistent Ollama refusal hint, record-based Ollama
  banner, vanished-container tolerance after wait, and the missing restart-from-record test.
- Deferred minors from the final review:
  - misleading "Ollama forwarding is disabled" warning for a non-loopback URL without the channel role;
  - an MCP endpoint at the Ollama address does not satisfy the exact `agents-safe.ollama` comparison;
  - concurrent `cline-safe update` runs share the fixed `bin/.cline.new` staging name;
  - `AGENTS_SAFE_NPM_REGISTRY` is undocumented in `cline-safe.md`;
  - `--force-exec` usage text does not mention that it also bypasses the Ollama check.
- 2026-10-28: `/simplify` pass: one `ProductConfig` section type with `ProjectConfig.Product`; `cli.Config.StateRole`
  and `ResolvedConfig.DefaultRoles` replace per-product argv fields, `SelectArguments`, and home-absent flags (the
  plan's `WarnWhenClineHomeAbsent` no longer exists); shared `cli.RunUpdate` and `updateInstallation`; shared JSON
  MCP discovery; the updater skips an already-installed version.
- 2026-12-04: the Ollama-specific forwarding of this plan (the `[ollama]` settings, `--ollama-enabled`, the
  `agents-safe.ollama` label) was replaced by the neutral `[host_ports]` section in
  [Host Port Forwarding](2026-12-04-host-port-forwarding-exec-plan.md). The Cline launcher, state mount, hub
  isolation, and updater of this plan remain.
- 2026-12-04: the deferred minors above are closed by that plan: the three Ollama items no longer apply, the
  updater stages into a unique `mktemp` file, and `AGENTS_SAFE_NPM_REGISTRY` is removed.
- 2026-12-06: the owner accepted the plan.
