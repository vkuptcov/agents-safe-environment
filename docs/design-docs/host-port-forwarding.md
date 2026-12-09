# Host Port Forwarding into Shared Agent Containers

Status: Implemented

Scope:

- the `[host_ports]` section of the launcher configuration;
- how a configured port becomes a relay endpoint, a container listener, and a banner line;
- the single `--no-host-ports` switch that disables every host forward;
- session reuse with respect to the forwarded set.

The relay sidecar, the channel, and the container listeners remain owned by
[Host MCP Access](host-mcp-forwarding.md). Typed configuration, layering, and the creation fingerprint remain owned
by [Project Launcher Configuration](project-launcher-configuration.md).

## Purpose and Intent

### Problem

An agent in the session container often needs a service that listens on the host's loopback. The first case was
Cline talking to host Ollama on `127.0.0.1:11434`.

That first design forwarded exactly one address and named it after Ollama. A model is not always served there:

- an LLM gateway such as stratallm listens on its own port;
- Ollama itself can run on a non-default port;
- a developer can run both at once.

The first design also let each product decide whether it wanted the forward. The creation order then mattered: a
session created by `codex-safe` lacked the forward, and `cline-safe` was refused.

### Worked Example

Before:

```text
config:      [ollama] url = "http://127.0.0.1:11434"   one address, named after one product
terminal A:  codex-safe  -> session created without the forward
terminal B:  cline-safe  -> refused: the session lacks the Ollama forward
```

After, in `.agents-safe/common.toml` or `.agents-safe/config.toml`:

```toml
[host_ports]
ollama = 11434
stratallm = 4000
```

```text
terminal A:  claude-safe -> Forwarding host endpoints: host_ports:ollama -> localhost:11434
                            Forwarding host endpoints: host_ports:stratallm -> localhost:4000
terminal B:  cline-safe  -> joins the same session, both ports are already forwarded
```

With no `[host_ports]` section at all, every session forwards `ollama = 11434`.

### Chosen Shape

- Named ports: `[host_ports]` maps a name to a host loopback port. The name says what the port is for.
- Both layers: the section is accepted from the tracked `common.toml` and from the local `config.toml`. A list in
  `common.toml` reaches every worktree of the project, and a local section replaces it for one worktree.
- One set for every product: every launcher resolves the same set, so any product can join any session.
- Ordinary relay endpoints: a port joins the same endpoint set as the discovered MCP servers. It uses the same
  channel, sidecar, container listeners, fingerprint, and label.
- One switch: `--no-host-ports` disables every host forward, MCP servers included. It replaces `--no-host-mcp`.

### Success Criteria

- A model served on any host loopback port is reachable from the container at the same port, through both
  `http://127.0.0.1:<port>` and `http://localhost:<port>`.
- `cline-safe` reaches host Ollama on the default port with no launcher configuration.
- `cline-safe` joins a session that `codex-safe` or `claude-safe` created, and the reverse.
- A port list written once in `common.toml` applies in every worktree of the project.
- `--no-host-ports` yields a session with no relay, no channel, and no listener. An empty set does not: a session
  with forwarding enabled gets a channel and a relay, so it can grow ([Growing the Forwarded Set](host-port-growth.md)).

### Tradeoff

- Every product sees every port. A session created by `codex-safe` also forwards the Ollama port.
- Every session has a relay by default. The built-in port removes the zero-cost path that a session without MCP
  servers had: one sidecar container and one channel directory per session.
- A removed port waits for a restart. A port added to the section while a session runs joins the session on the
  next launch, and a port removed from it stays forwarded until the session restarts, as
  [Growing the Forwarded Set](host-port-growth.md) defines. A session created with `--no-host-ports` cannot grow.

Approaches considered:

- One set for every product (chosen): the list is the developer's own launcher configuration, so the developer
  has already decided what the sandbox may reach. It removes the creation-order problem and the asymmetric reuse path.
- Per-product selection by name (`[cline] host_ports = ["ollama"]`): each agent sees only its ports, but sessions
  stay non-interchangeable and reuse must compare sets asymmetrically.
- Per-product on/off for the whole list: the first design with new names. The port names become labels only, and
  the reuse complexity stays.

## Contract

### 1. Configuration

`[host_ports]` is a TOML table of `name = port` entries:

```toml
[host_ports]
ollama = 11434
stratallm = 4000
```

- Layers: `common.toml` and `config.toml` may both contain the section.
- Layering: a section in `config.toml` replaces the section of `common.toml` completely, as a present list replaces a
  list. The entries are not merged by name.
- Override warning: when both files contain the section and the sections differ, the launcher prints the existing
  override warning once for `host_ports`.
- Name: lowercase ASCII letters, digits, and `_`, as for every other configuration key.
- Port: an integer from 1 to 65535.
- Duplicate port: two names for one port fail preflight, and the message names both.
- Built-in default: when neither file has a `[host_ports]` section, or there is no configuration at all, the set
  is `ollama = 11434`.
- Replacement: a section in either file replaces the built-in default completely. It is not merged with it.
- Empty section: `[host_ports]` with no entries forwards no port. In `config.toml` it also cancels the ports of
  `common.toml` for that worktree.
- Generated files: `agents-safe init` writes the section into `config.toml` only, and only when it finds ports in
  host OMP configuration; see [Safe OMP Integration](omp-safe.md#6-omp-ports-in-agents-safe-init). It never writes
  `common.toml`. For an existing `config.toml` plain init lists the new ports as an available update and leaves the
  file alone; `agents-safe init --update` adds them; see
  [Configuration Updates](project-launcher-configuration.md#7-configuration-updates).

No CLI flag adds a port. The section is the only source.

### 2. Endpoints

Each entry becomes one relay endpoint with host `localhost` and the configured port.

- Container listeners: `127.0.0.1:<port>` and `[::1]:<port>`, under the existing `localhost` listener rule. A leg
  whose address family is unavailable is logged and skipped; at least one must bind.
- Host destination: the sidecar dials `localhost:<port>` in the host network namespace.
- Endpoint name: `host_ports:<name>`, next to the existing `codex:`, `claude:`, and `cline:` names.
- Merge: the ports are merged with the discovered MCP endpoints into one canonical set. An MCP server that names
  the same `localhost:<port>` shares the endpoint and both names appear on one banner line.
- Collision: an MCP endpoint that needs the same container listener with a different host, for example
  `127.0.0.1:<port>`, collides with a port entry. For a port from a `[host_ports]` section this fails preflight under
  the existing rule; for the built-in port see [section 5](#5-explicit-requests-and-the-built-in-default). The
  message must read correctly for a port entry, not only for MCP servers.
- Banner: one line per endpoint in the form `Forwarding host endpoints: <names> -> <address>`. It replaces the
  MCP-specific and Ollama-specific banner lines.

A host where nothing listens on a port does not fail the launch. A connection inside the container is accepted and
then closed, and a later connection succeeds once the service starts.

### 3. The `--no-host-ports` Switch

`--no-host-ports` and `common.no_host_ports` disable every host forward for the session:

- no product MCP configuration is read;
- no OMP configuration is read for ports: a config-less launch skips OMP port discovery, and `omp-safe` reports no
  port gap;
- `[host_ports]` contributes no endpoint;
- no channel, relay sidecar, container listener, or channel mount is created.

The switch changes endpoint resolution only. The whole configuration is still validated: an invalid port or a
duplicate port fails preflight with the switch set.

`common.no_host_ports` stays a portable key.

Resolution order is unchanged: an explicit flag, then `config.toml`, then `common.toml`, then `false`.

The earlier names:

- Flag: `--no-host-mcp` is removed. It is an unknown flag.
- Key: `common.no_host_mcp` remains accepted as a silent alias of `common.no_host_ports`, with any value. Existing
  generated `common.toml` files therefore keep working, and one file serves an older and a newer launcher.
- Same meaning everywhere: the alias takes part in layering and in override warnings as `common.no_host_ports`.
- Both in one file: a file that sets both keys fails preflight, and the message asks for `common.no_host_ports`
  only.
- Generated file: `agents-safe init` writes `no_host_ports`.

### 4. Session Reuse

The forwarded set is one set, but it is no longer fixed at container creation. It grows on launch under
[Growing the Forwarded Set](host-port-growth.md):

- the creation fingerprint covers the resolved "forwarding disabled" value, not the endpoint addresses;
- the `agents-safe.host-mcp` label of the session records the set at creation, and the label of the relay sidecar
  records the set the relay serves;
- a launch joins a running or stopped session when the fingerprint matches, and adds the `[host_ports]` entries and
  the built-in port that the relay lacks;
- `--force-exec` keeps its meaning: it executes in the existing session and never grows its set.

There is no per-product request, no separate port label, and no asymmetric comparison.

Relay adoption and recovery follow [Host MCP Access](host-mcp-forwarding.md):

- Running session: a launch with nothing to add leaves the relay alone. A launch that adds entries replaces the
  sidecar with one that serves the larger set.
- Stopped session: before a restart the channel directory and the sidecar are rebuilt with the relay set formula of
  [Growing the Forwarded Set](host-port-growth.md#1-growth-on-launch). Under `--force-exec` with a fingerprint
  mismatch they are rebuilt from the set the container recorded, also when the current set is empty.
- Forced reuse: a `--force-exec` launch with a fingerprint mismatch prints the mismatch warning and not the endpoint
  banner, as it does today.

### 5. Explicit Requests and the Built-in Default

An explicit request is a requirement. The built-in default is best-effort.

The channel needs a valid `XDG_RUNTIME_DIR` and a socket path within the platform limit. The rules below apply only
when forwarding stays enabled after `no_host_ports` and the `host_mcp_channel` mount role are applied. An empty set
now gets a channel and a relay when a usable channel directory exists, so that it can grow. It never fails for the
lack of one; an empty `[host_ports]` section requests nothing.

Explicit entries are the ports of a `[host_ports]` section and the discovered MCP endpoints:

- No channel: a launch that has to create the channel fails, as it does today for MCP endpoints. The message
  names `--no-host-ports`. A launch that joins a running session does not create a channel.
- Collision: two explicit entries that need one container listener fail preflight.

The built-in port, used when neither file has a `[host_ports]` section:

- No channel: when the set holds nothing but the built-in port, the launcher prints one warning and resolves an
  empty set. The warning names the cause and the port that is not forwarded. A session created this way has no
  channel and cannot grow; the launch also prints `warning: no host port channel is available; this session cannot
  forward ports added later`. A later launch that joins such a session with growable entries it lacks prints one
  warning that names them and says that the session must be recreated.
- Collision: when a discovered MCP endpoint needs the same container listener, the built-in port is omitted with
  one warning and the MCP endpoint is kept.

Both decisions are made while the set is resolved, before the fingerprint is computed. A launch from a terminal
without a channel therefore creates and joins sessions that forward nothing.

The no-channel decision checks what can be checked without creating anything: `XDG_RUNTIME_DIR` and the socket
path length. A failure after that check is a launch error, as for any forwarded endpoint: an I/O error while the
channel directory is created, or a relay sidecar that does not start. An empty `[host_ports]` section or
`--no-host-ports` turns the built-in port off.

An omitted `host_mcp_channel` mount role disables ports together with MCP servers, with the existing warning.

## Invariants

- Only the launcher's own two files select a host port. `agents-safe init` may propose entries for them from host OMP
  configuration. A launch never forwards a port from that configuration; `omp-safe` reads it only to report the
  ports `agents-safe init --update` would add ([Safe OMP Integration](omp-safe.md#boundaries-and-non-goals)).
- Every product launcher resolves the same forwarded set for one worktree and one terminal environment.
- The forwarded set of a session only grows after the container is created, and only by a launch that prints the
  added entries.
- A launch that creates a session, or joins one with a matching fingerprint, prints its non-empty forwarded set
  before the command starts.
- The built-in port never makes a launch fail for the two reasons of
  [section 5](#5-explicit-requests-and-the-built-in-default): a host without a usable channel directory, and a
  listener collision with an MCP endpoint.

## Boundaries and Non-Goals

- No live removal. A port leaves a session only when the session restarts or is recreated. An MCP server added on
  the host during a session is forwarded in a new session, or through a `[host_ports]` entry now
  ([Growing the Forwarded Set](host-port-growth.md)).
- No per-product port lists and no per-product switch.
- No non-loopback destinations. A LAN or public address already works through ordinary container egress.
- No choice of loopback address per port. A service that must be reached at a specific loopback IP literal is out of
  scope until someone needs it.
- Port discovery reads only host OMP configuration
  ([Safe OMP Integration](omp-safe.md#6-omp-ports-in-agents-safe-init)). It feeds `agents-safe init` and a launch
  without `config.toml`, which forwards what init would write; with a `config.toml` only the file selects ports, and
  `omp-safe` reports the missing ones as a gap. Cline's, Codex's, and Claude's own model settings are not read.
- The launcher neither starts nor configures the services behind the ports.
- Internal names keep the `host-mcp` spelling: the `hostmcp` package, the `agents-safe.host-mcp*` labels, the
  `AGENTS_SAFE_HOST_MCP` variable, the `host_mcp_channel` role, and the sidecar name. Renaming them is not part of
  this design.

Trust boundary of the launcher configuration:

- Owner: both files are the developer's own launcher configuration in the developer's own repository. A port list
  in the tracked file is a decision the developer made or accepted through Git.
- Read-only in the session: the worktree's `.agents-safe` directory, which holds both files, is mounted read-only,
  so a process in the session cannot edit `[host_ports]` by mistake and widen a later launch. This guards against
  mistakes, not against a hostile agent, as
  [Growing the Forwarded Set](host-port-growth.md#9-read-only-launcher-configuration) states.
- Visibility: the banner line is the signal that a port is forwarded. A change to `common.toml` also shows in
  `git diff`; a change to the ignored `config.toml` does not.
- Narrowed rule: [Host MCP Access](host-mcp-forwarding.md) says repository-controlled configuration never widens
  host loopback access. That rule keeps applying to product configuration in the repository, such as `.mcp.json`,
  plugins, and `.clinerules`. It does not apply to `[host_ports]`, and the wording there is updated to say so.

Anti-goals, which would make the change a failure even if it works:

- a launch order in which one product launcher cannot join another's session;
- an existing `codex-safe` or `claude-safe` setup that stops launching because of the built-in port.

Not fixed by this design, left to the implementation:

- the Go type and overlay shape of the section;
- how the fingerprint input encodes the renamed switch, and whether the schema version changes again;
- the exact wording of warnings and errors beyond what is quoted above.

## Test Plan

- Configuration tests: default set, replacement, empty section, invalid name, invalid port, and duplicate port.
- Layering tests: the section in `common.toml` only, in `config.toml` only, and in both; a local section replaces
  the tracked one without merging; an empty local section cancels the tracked ports; the override warning.
- Rename tests: `--no-host-ports` and `common.no_host_ports` resolution order; `common.no_host_mcp` as an alias in
  either layer, including an override warning across layers in both spellings; both keys in one file;
  `--no-host-mcp` rejected.
- Disabled-launch tests: with valid non-empty ports and a malformed product MCP file, the flag and each config
  spelling give no discovery failure, no channel, no sidecar request, no channel mount, and no forwarding variable.
  An invalid port still fails with the switch set.
- Built-in default tests: a collision with a discovered MCP endpoint omits the built-in port with a warning; the
  same collision with a `[host_ports]` entry fails; an empty section without `XDG_RUNTIME_DIR` launches silently.
- Restart tests: a stopped session restarts with the relay set of
  [Growing the Forwarded Set](host-port-growth.md#1-growth-on-launch); under `--force-exec` with a fingerprint
  mismatch, from the creation set only, also when the current set is empty.
- Endpoint tests: `localhost` listeners for a port, merge with an MCP server on the same endpoint, collision with a
  loopback IP literal on the same port, and banner lines.
- Fingerprint tests: a changed port list does not change the fingerprint; each way to disable forwarding does; the
  product that launches does not.
- Reuse tests: every product pair joins in both orders; a launch with nothing to add does not touch the relay.
- Channel tests: missing `XDG_RUNTIME_DIR` with the built-in default warns and forwards nothing; with an explicit
  section it fails and names `--no-host-ports`.
- Docker request tests: no `agents-safe.ollama` label; the `agents-safe.host-mcp` label carries the
  port endpoints, and the `AGENTS_SAFE_HOST_MCP` variable carries only the channel directory.
- Sysbox smoke tests: a stub HTTP server on a host loopback port answers inside the container on both `127.0.0.1` and
  `localhost`; `cline-safe` joins a session created by `codex-safe`.

## Where the Code Lives

- `internal/launcher/projectenv/`: the `[host_ports]` schema, layering, validation, and encoding.
- `internal/launcher/hostmcp/`: the port endpoints, merge, collision message, and banner lines.
- `internal/launcher/`: set resolution before the fingerprint, the channel-unavailable rule, and relay reuse.
- `internal/cli/`, `internal/launchcli/`, `cmd/*-safe/`: the `--no-host-ports` flag.
- `tests/smoke/`: the real Docker and Sysbox boundary.

## Related Design

- [Host MCP Access from Shared Agent Containers](host-mcp-forwarding.md)
- [Project Launcher Configuration](project-launcher-configuration.md)
- [Safe Cline Integration](cline-safe.md)
