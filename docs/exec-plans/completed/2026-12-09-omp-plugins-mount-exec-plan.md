# OMP Plugins Mount

Status: completed
Created: 2026-12-09
Design: [omp-safe.md](../../design-docs/omp-safe.md)
Scope: `internal/launcher/projectenv`, `internal/launcher/launchplan`, `internal/launcher`,
`docs/design-docs/omp-safe.md`, `docs/design-docs/project-launcher-configuration.md`, `README.md`

## Objective

Sessions currently run OMP without the host's installed plugins: `~/.omp/plugins` is container-local and empty by
design. Add the optional mount role `omp_plugins` so a managed OMP session sees and can extend the host's plugin
registry, skills, and plugin cache, at the same trust level as every other product state mount.

## Done Criteria

- A session launched on a host whose `~/.omp/plugins` exists reads the host plugin registry and skills in OMP
  commands; `omp plugin list` inside the session shows the host's plugins.
- The mount is read-write: a session can add, edit, or delete plugin files on the host, like `omp_state`.
- On hosts with the XDG OMP layout, or without OMP state, the role is absent with no new failure mode; an OMP host
  without `~/.omp/plugins` gets the role and cold creation materializes the directory with mode 0700; existing
  hosts' containers are recreated once by the fingerprint bump.
- An existing `config.toml` that omits the role reports the omission through the existing degradation and
  `agents-safe init --update` paths, with no new product warning for a host that never had the directory.

## Current Baseline

- `omp-safe.md` §2 states installed plugins are unavailable in sessions (container-local `~/.omp/plugins`).
- Experiment (2026-12-09): OMP tolerates a read-only plugins directory — `omp plugin list` exits 0,
  `omp plugin doctor` passes, no lock-file writes or errors; manual mutation attempts fail only on write.
- The only OMP host state shared today is `omp_state` (`~/.omp/agent`, rw) plus the derived session-lease bind.

## Implementation Decisions

- **Read-write, not read-only.** The plugins directory is product state like `~/.omp/agent`: a session can
  already change code the host OMP loads through hooks, extensions, and `.env` (omp-safe.md §2, accepted trust
  level), so a read-only bind would close no escape path while breaking in-session plugin installs. The owner
  confirmed the switch after the implementation review (F-001); the initial implementation was read-only.
- **Same XDG guard as `omp_state`.** On an XDG-layout host `~/.omp/plugins` is stale data from before the move;
  the role stays absent there, reusing `HostEnvironment.OMPStateUnavailable`.
- **Absent is silent for hosts without the directory.** Like `host_git_config`: the default snapshot simply lacks
  the entry, and the product gap machinery reports it when a configuration omits a role the host default provides.
  No new warning text for "host never had plugins".
- **Fingerprint bump to version 12.** The role is a creation-time mount; existing containers are recreated once.

## Phases

### 1. Role and resolution

  Purpose: the launcher resolves and mounts `~/.omp/plugins` read-write per the design.
Status: done
  Done when: a default config on a host with `~/.omp/plugins` contains the `omp_plugins` role read-write; absent and
XDG hosts keep working unchanged; the fingerprint records the new creation-time mount.

### 2. Tests

Purpose: prove the present, absent, XDG, and degradation behaviors, and the fingerprint bump.
Status: done
Done when: new tests cover the role end to end and the existing suites pass unchanged except the version assertion.

### 3. Documentation

Purpose: the durable contracts stop claiming plugins are unavailable.
Status: done
  Done when: `omp-safe.md`, `project-launcher-configuration.md`, and the README describe the plugins share, and
`make check-docs` passes.

## Validation Gates

- `gofmt -l` on changed files prints nothing.
- `go test ./internal/launcher/... ./internal/cli/... ./internal/launchcli/... ./cmd/...` passes.
- `make lint` and `make test` pass (launcher change).
- `make check-docs` passes after the doc updates.

## Risks and Constraints

- A host plugins directory that is a broken symlink is rejected; a valid one is canonicalized like every other
  optional directory, so the session sees exactly what the host OMP sees.
- Writes OMP makes inside the plugins directory (registry updates, cache installs, lock files) reach the host
  directory; that is the intended plugin-install flow, and OMP's own lock file serializes concurrent installs.
- One-time container recreation for every existing session on upgrade; expected fingerprint behavior.

## Out of Scope

- Sharing the OMP installation volume contents beyond what `omp-safe update` already does.
- Any change to the XDG-layout handling of `omp_state`.

## Progress Notes

- 2026-12-09: implemented. `RoleOMPPlugins` in `projectenv`, degradation entry and message in `launchplan`,
  `HostEnvironment.OMPPluginsDir` resolution with the `omp_state` XDG guard, default read-only mount,
  fingerprint schema version 12 (baselines updated), `WithOMPStateCause` (now `WithOMPHostCause`) extended to the plugins role, host
  environment validation includes the plugins directory. New `omp_plugins_test.go` covers present, absent,
  XDG-guarded, degradation, and explicit-config-on-XDG-host cases. Docs updated: `omp-safe.md` (§2 table and
  resolution, Tradeoff, Shared Session Contract, Boundaries), `project-launcher-configuration.md` (schema 12
  paragraph, role list, role table, warning texts, configuration-gap causes, init --update), README OMP section.
- `go test ./internal/launcher/... ./internal/launchcli/... ./internal/cli/... ./cmd/...` passes;
  `gofmt -l` clean on changed files. `make lint`, `make test`, `make check-docs` run at the end of the change.
- 2026-12-09: Codex review (`gpt-6.2-astra`, read-only sandbox) findings and responses:
  - *Valid symlink followed*: by design and consistent with every other optional directory —
    `canonicalOptionalDirectory` rejects only broken symlinks; the session sees exactly what host OMP sees,
    which follows symlinks itself. Corrected the Risks wording that claimed symlinks are rejected.
  - *Writable `additional` bind nested under the RO plugins mount retained by normalization*: not a boundary
    violation — `additional` mounts already accept any canonical absolute host source, so a user can expose the
    plugins directory read-write to another target without any nesting; retaining a child whose mode differs
    from its parent is the existing normalization contract (worktree-registry precedent). No change.
  - *Docker `readonly` does not force submounts read-only on kernels < 5.12*: real, but pre-existing for every
    read-only bind in the launcher (git config, personal skills, registry); deferred to the tech debt tracker
    as TD-12 rather than fixed plugins-only.
  - *Smoke coverage*: extended `TestSysboxOMPStateInstallationAndIsolation` with a host plugins marker —
    readable in the session, write refused, read-only mount asserted. The real-host run needs `GO_SMOKE=1` and
    Sysbox; it compiles and skips like the rest of the smoke suite here.
  - *Plan status and catalog*: top-level status set to `in review`; plan added to the execution-plan catalog.
- 2026-12-09: implementation review (Claude Opus 5.5, verdict NEEDS DECISION) F-001: the read-only bind
  contradicted the accepted threat model — `omp_state` already shares hooks, extensions, and `.env` read-write
  (code host OMP executes), and `claude_home` shares `~/.claude` read-write including its plugins directory, so
  the RO bind closed no escape path. Owner decision: switch the bind to read-write. Removed `ReadOnly` from the
  default mount (comment now "Optional: persist host OMP plugins."), updated the `omp.go` and schema-12
  comments, pinned rw in `omp_plugins_test.go`, and flipped the smoke test (session write expected to succeed
  and reach the host; mount asserted rw). Fingerprint schema stays 12; the resolved config hash changes, so
  existing containers are recreated once. Docs updated: `omp-safe.md`, `project-launcher-configuration.md`
  (schema-12 paragraph, role table `rw`, configuration-update wording), README. F-002 to F-004 fixed as
  recorded in the review report's Implementation Responses.
- 2026-12-09: re-review F-005 fixed: the plugins role now resolves whenever `omp_state` resolves (non-XDG host),
  so a host that never installed a plugin gets the mount from the first launch. `resolveHostEnvironment` derives
  `~/.omp/plugins` in that case; `Plan.OMPPluginsDir` carries it; `validateExistingMount` and
  `validateConfiguredMountProtection` skip only `ErrNotExist` for this role; cold creation and restart call
  `materializeOMPPluginsDir` (0700, rejects non-directories and symlinks, like the lease directory). Docs updated:
  `omp-safe.md` §2 resolution, `project-launcher-configuration.md` role table and degradation wording. Tests
  extended: state-only resolution, missing-source plan resolution, materialization cases. Fingerprint schema stays 12.- 2026-12-09: implementation re-review 2 (Claude Opus 5.5) F-006: on a host whose `~/.omp` is a symlink, the
  missing-directory source `<home>/.omp/plugins` changed to the canonical path once materialized, so a written
  `config.toml` failed every later launch with "differs from the host-specific default". The source now comes from
  the canonical `~/.omp`, as the lease directory does; `TestResolveHostEnvironmentOMPPluginsStableUnderSymlinkedRoot`
  pins it.
- 2026-12-10: simplify pass. The missing-source exemption is one `createdOnLaunch` role policy used by
  `validateExistingMount`, the worktree-registry protection, and the dependency-cache overlap check. The third site
  was missed before: an OMP host without plugins and with any dependency cache failed resolution
  (`TestResolveOMPPluginsMissingHostSourceWithDependencyCache`). `materializeHostDirectory` takes a mode and serves
  the lease and plugins directories. `resolveOptionalOMPPlugins` is extracted, the canonical `~/.omp` comes from
  `launchplan.HostOMPRoot` for both the lease and plugins sources, `Plan.OMPPluginsDir` is read from the config role
  map, and `WithOMPStateCause` is renamed `WithOMPHostCause`.
- 2026-12-10: owner accepted; moved to `completed/`.
