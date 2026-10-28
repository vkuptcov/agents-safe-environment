# Safe Cline Integration with Host Ollama

Status: Implemented

Scope:

- the `cline-safe` host command and Cline CLI argv policy;
- host Cline state exposed to managed sessions, and isolation of Cline's hub daemon from the host;
- the Docker-managed Cline installation and update path;
- forwarding of a host-loopback Ollama endpoint into the session container, per product;
- Cline as a third source of host-loopback MCP endpoints;
- asymmetric reuse of a running or stopped session container with respect to Ollama forwarding.

The common Sysbox boundary, mounts, identity, nested Docker, and lifecycle remain owned by
[Safe Environment](agents-safe.md) and [Go Session Manager](go-session-manager.md). The relay sidecar, channel, and
container listeners remain owned by [Host MCP Access](host-mcp-forwarding.md). Typed configuration and the creation
fingerprint remain owned by [Project Launcher Configuration](project-launcher-configuration.md). This document
states the changes it requires in each.

## Purpose and Intent

### Problem

Cline is a terminal coding agent that can drive a local model through Ollama. The developer runs Ollama on the host;
it listens on `127.0.0.1:11434` and holds the downloaded models. The environment can launch Codex and Claude Code,
but there is no managed Cline installation, no Cline state, and no product launcher.

Even an ad hoc Cline started through `agents-safe` cannot reach Ollama. Cline's provider config stores
`http://127.0.0.1:11434`, and inside the container that address is the container's own loopback. This is the same
two-barrier problem that [Host MCP Access](host-mcp-forwarding.md#problem) solves for MCP servers.

### Worked Example

Before:

```text
terminal A: codex-safe              -> managed project container
terminal B: agents-safe -- cline    -> no managed Cline, no ~/.cline
            Ollama at 127.0.0.1:11434 -> connection refused inside the container
```

After:

```text
terminal A: cline-safe  -> managed project container, Ollama forwarded -> host Ollama, host models
terminal B: claude-safe -> joins the same container; the forward is present but unused
```

Joining in the other order is refused with a precise hint:

```text
terminal A: codex-safe  -> container created without the Ollama forward
terminal B: cline-safe  -> refused: the session lacks the Ollama forward 127.0.0.1:11434;
                           finish the active session, or set [ollama] mode = "on" for mixed use
```

### Chosen Shape

- `cline-safe`: a thin product launcher over the same discovery, config resolution, Docker lifecycle, and session
  wrapper as `codex-safe` and `claude-safe`.
- Installation: a daemon-local named volume `agents-safe-cline`, written only by a maintenance container and mounted
  read-only into every session.
- State: host `~/.cline` mounted read-write at the same path, so providers, models, MCP settings, rules, hooks,
  skills, and session transcripts are shared with host Cline; Cline's databases are kept per project.
- Ollama: one explicitly configured endpoint, forwarded through the existing relay sidecar. Each product decides
  whether it needs the forward; Cline needs it by default, the other products do not.
- MCP: Cline's trusted global MCP settings join the existing host-MCP endpoint union.
- Reuse: a container that has the Ollama forward serves every product; one without it serves only products that do
  not request it.

### Success Criteria

- `cline-safe` with host Cline configured for Ollama reaches the host model with no change to Cline config or to
  Ollama's bind address.
- Any product can join a container created by `cline-safe`.
- A product that requests the Ollama forward is refused, with an actionable message, by a container that lacks it.
- `[ollama] mode = "on"` makes every launch order work.
- Host Cline and container Cline never attach to each other's hub daemon.
- A project session cannot modify the managed Cline installation.

### Tradeoff

Per-product defaults make the creation order matter. Asymmetric reuse removes the harmless direction (an unused
forward) from the conflict set but keeps the harmful one. A live addition of a forward to a running relay would remove
the conflict entirely; it is rejected for now because relay endpoints and container listeners are creation-time state.

## Contract

### 1. Public Command

`cline-safe [common launcher flags] [--ollama-enabled[=BOOL]] [-- CLINE ARG...]` always executes the managed Cline
binary. Arguments after `--` are Cline arguments, never an arbitrary executable and never shell text.

- Default argv: none. Cline already defaults to tool auto-approval; `[cline].arguments` are prepended exactly as
  `[codex].arguments` and `[claude].arguments` are.
- `cline-safe update`: dispatched before Git discovery. It needs the host Docker daemon and default image, but no
  project and no Sysbox. `cline-safe -- update` remains a normal in-session Cline invocation.
- `--ollama-enabled[=BOOL]`: accepted by every `*-safe` command; see [section 5](#5-ollama-forwarding).

### 2. Cline State

Cline state is optional host state, separate from the installation volume:

- source: `~/.cline` on the host, canonicalized without contacting Docker;
- target: `<host-home>/.cline` inside the container, read-write;
- role: a new optional mount role `cline_state`.

Absent `~/.cline` is degradable: the launcher warns and Cline uses ephemeral container state. A full `common.mounts`
snapshot in an existing `config.toml` that omits `cline_state` is not silently widened; it warns and runs ephemeral,
exactly as for the Claude roles.

`--config` and `--data-dir` are not passed. Cline's default resolution already selects `~/.cline` and
`~/.cline/data`. Host `CLINE_DIR` is not honored by this design.

The mount is read-write because provider credentials, OAuth tokens, settings, and session databases are mutable. It
exposes them to every process in the session, as the Codex and Claude state mounts already do.

### 3. Hub Isolation

Cline CLI runs a background hub daemon and finds it through a discovery record under the Cline data directory. The
record names a loopback `ws://127.0.0.1:<port>` address, a PID, and an auth token.

With `~/.cline` shared, the default record location is shared too. A container Cline would read the host hub record
and dial an address that does not exist in its namespace; worse, it could overwrite the host record with its own.

Contract:

- Every managed command sets `CLINE_HUB_DISCOVERY_PATH` to a container-local path outside the `~/.cline` mount.
- All hub discovery, lock, and owner files therefore live in container-local storage and vanish with the container.
- Host Cline and container Cline never observe each other's hub.
- The hub daemon is an ordinary container process. It is not a session-manager registration, so it does not extend
  container lifetime; the container stops after the last registered command and the idle timeout.

Cline 3.0.74 recognizes `CLINE_HUB_DISCOVERY_PATH`; on the host its record and lock files sit side by side in
`~/.cline/data/locks/hub/`. If a release leaves any hub file under the mounted `~/.cline`, a session-local tmpfs over
that hub directory inside the `cline_state` bind is the accepted substitute. The isolation contract above is fixed;
the mechanism is not.

The hub also owns SQLite databases under `~/.cline/data/db/`. On start it marks every `running` run as
`interrupted`, and it executes the schedules in `cron.db`. A container hub sharing those files would interrupt host
runs and duplicate host schedules. Contract:

- Every managed command sets `CLINE_DB_DATA_DIR=<home>/.cline/data/agents-safe/<project-key>/db`, where
  `<project-key>` is the session container's deterministic project key.
- Container Cline databases (session index and search, tasks, cron, connectors, hub runs and events) therefore
  persist per project and are never shared with host Cline or with another project's container.
- Settings, providers, MCP settings, rules, hooks, skills, and session transcript files stay shared.
- Host Cline does not list container sessions, and schedules created in a container run only in that project's
  container.

### 4. Managed Installation and Updates

The Docker named volume `agents-safe-cline` is mounted at `/opt/agents-safe/cline`, read-only in every session. The
managed executable path is:

```text
/opt/agents-safe/cline/bin/cline
```

Cline is published to npm as a `cline` wrapper package plus per-platform packages such as `@cline/cli-linux-x64`
and `@cline/cli-linux-arm64`. Each platform package carries one self-contained compiled binary with its runtime
embedded. The wrapper only resolves that binary.

`make docker-build` and `cline-safe update` run `/usr/local/bin/cline-safe-update` in an ordinary attached container
with the volume read-write. The updater:

1. reads the `latest` dist-tag of `cline` from `registry.npmjs.org`;
2. selects `@cline/cli-linux-<arch>` for the container architecture, at the exact version pinned in the wrapper's
   `optionalDependencies`;
3. downloads that tarball and verifies it against the registry's `dist.integrity` SHA-512;
4. extracts the binary into a staging directory inside the volume and atomically replaces `bin/cline`.

When the installed binary already reports the pinned version, the updater stops after step 1 without downloading
the tarball.

Neither `npm` nor the Node wrapper is installed; the image needs no new package. This layout and the self-contained
binary were observed in Cline 3.0.74. If a release stops shipping a self-contained binary, the work returns to design
rather than adding `npm` to the image, because that is a new dependency. Every session sets
`CLINE_NO_AUTO_UPDATE=1`. In-session `cline --update` is not supported and fails against the read-only volume.

Updating the volume does not restart active sessions; the next process start observes the new binary.

### 5. Ollama Forwarding

#### Configuration

A new portable section, valid in `common.toml` and `config.toml`:

```toml
[ollama]
mode = "auto"                   # on | off | auto
url  = "http://127.0.0.1:11434"
```

Each product section gains one portable key:

```toml
[cline]
ollama_enabled = true

[codex]
ollama_enabled = false

[claude]
ollama_enabled = false

[agents]
ollama_enabled = false
```

Generated `common.toml` includes `[ollama]` with its defaults and the new `[cline]` section. Existing `common.toml`
files are never rewritten; missing keys take the defaults above.

#### Resolution

The launching command resolves one boolean, "this launch requests the Ollama forward":

1. explicit `--ollama-enabled[=BOOL]` on the command line;
2. otherwise `mode = "on"` → true, `mode = "off"` → false;
3. otherwise (`auto`) the launching product's `ollama_enabled`;
4. otherwise the product default: true for `cline-safe`, false for `codex-safe`, `claude-safe`, and `agents-safe`.

`--no-host-mcp` does not affect this resolution. MCP and Ollama are separate capabilities.

#### Endpoint

`url` is parsed with the same loopback rules as host-MCP URLs:

- loopback host with an explicit or scheme-default port: the endpoint is `host:port`;
- non-loopback host: nothing is forwarded, because the address is already reachable through ordinary container egress;
- malformed URL or invalid port: launch fails.

`url` must name the same host and port that Cline dials. The default matches an explicit Cline base URL of
`http://127.0.0.1:11434`. A Cline left on its `localhost` default needs `url = "http://localhost:11434"`, which
follows the host-MCP listener rules for `localhost`. The launcher neither reads nor warns about Cline's own base URL.

When requested, the endpoint is added to the relay endpoint set. An Ollama endpoint identical to an MCP endpoint is
deduplicated; one that contends for the same container listener with a different destination is a collision and
fails the launch.

The startup banner prints the forward before the command starts:

```text
Forwarding host Ollama endpoint: 127.0.0.1:11434
```

A host where nothing listens on the port does not fail the launch. Cline reports Ollama as unavailable, and a later
request succeeds once Ollama is started.

### 6. Asymmetric Reuse

The Ollama endpoint is not part of the creation fingerprint hash. It is recorded in a separate container label:

- `agents-safe.ollama`: the canonical `host:port`, or the literal `absent`.

Reuse of a running or stopped session container requires both:

- the existing `agents-safe.launch-config` fingerprint matches;
- either this launch does not request the forward, or the container's `agents-safe.ollama` equals the requested
  endpoint.

A mismatch follows the existing active-container mismatch path. The message names the missing or different endpoint
and suggests `[ollama] mode = "on"` for mixed-product use. `--force-exec` keeps its current meaning: it executes in the
existing container anyway, without the forward.

A container created before this label existed has no label and is treated as `absent`.

Restarting a stopped container or recreating its sidecar rebuilds the relay from the container's recorded endpoint
set, including `agents-safe.ollama`, never from the current launch. A reusing launch that does not request the forward
therefore keeps it intact for other products.

### 7. Cline MCP Endpoints

Cline's global MCP settings become a third trusted source for [Host MCP Access](host-mcp-forwarding.md):

- source: `mcpServers` in Cline's resolved `cline_mcp_settings.json` under the host Cline data directory;
- eligible entries: loopback HTTP URLs, under the same rules as Codex and Claude entries;
- banner names: `cline:<server>`;
- `--no-host-mcp` skips this source with the others.

A missing file contributes nothing. An unreadable or unparsable file fails preflight, as for the other trusted
sources. Repository-level Cline configuration (`.clinerules` and similar) never widens host loopback access.

### 8. Shared Session Contract

Every cold session receives all three executable volumes and all resolved state mounts, so the creating product never
determines whether another can join, apart from the Ollama rule in [section 6](#6-asymmetric-reuse).

The new implicit volume and the new `cline_state` role increment the fingerprint `schema_version`. Every container
created by an older launcher becomes incompatible once, through the normal mismatch path.

## Boundaries and Non-Goals

- Ollama itself, its models, and its bind address are host-owned; the launcher neither starts nor configures them.
- Only one Ollama endpoint is supported; there is no list of model servers.
- Ollama endpoints are not discovered from Cline or any other product config; `[ollama].url` is the only source.
- No live addition of a forward to a running session; the forward set is creation-time state.
- Cline's `--worktree` creates worktrees under `~/.cline/worktrees/`, outside the mounted project; it is not handled.
- Cline's hub daemon and `--zen` background sessions are not session-lifetime leases.
- Host `CLINE_DIR` is not honored.
- Codex `--oss` or any other product's use of Ollama is not configured by the launcher; `ollama_enabled` only makes
  the endpoint reachable.

## Test Plan

- Command tests: argv precedence, `[cline].arguments`, update dispatch without Git or Sysbox, exit codes.
- Resolver tests: `cline_state` present, absent, and omitted from a full mount snapshot.
- Ollama resolution tests: every CLI × mode × product-key × product-default combination, and non-loopback, malformed,
  and colliding URLs.
- Reuse tests: requested-vs-label matrix for running and stopped containers, the unlabeled legacy case, and
  `--force-exec`.
- Host-MCP tests: Cline JSON source, deduplication across all three products, collision and parse failures.
- Docker request tests: read-only `agents-safe-cline` volume, `CLINE_NO_AUTO_UPDATE`, container-local
  `CLINE_HUB_DISCOVERY_PATH`, `agents-safe.ollama` label.
- Updater probe in ordinary Docker: integrity failure aborts without replacing the binary, and the extracted binary
  runs `--version`.
- Sysbox smoke tests: Cline state round-trip, read-only installation, a stub HTTP server on host loopback reachable
  at the same address from the container, a hub record created in the container not appearing in host `~/.cline`,
  and `cline-safe` joining a `codex-safe` container only when `mode = "on"`.

## Where the Code Lives

- `cmd/cline-safe/`: public launch and update dispatch.
- `internal/cli/`, `internal/launchcli/`: shared parsing, `--ollama-enabled`, product argv selection.
- `internal/launcher/projectenv/`: `[ollama]`, `[cline]`, and `ollama_enabled` schema and overlays.
- `internal/launcher/`: `cline.go`, `cline_update.go`, Cline state mount, exec environment, Ollama endpoint and
  label, the `ollamaMismatch` reuse predicate, and recorded-relay recovery in `host_mcp.go`.
- `internal/launcher/hostmcp/`: Cline MCP settings source.
- `container/cline-safe-update`, `container/Dockerfile`: updater and session environment.
- `tests/smoke/`: real Docker/Sysbox boundary.
