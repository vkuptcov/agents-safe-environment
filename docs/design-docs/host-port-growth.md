# Growing the Forwarded Set of a Live Session

Status: Implemented

Scope:

- how a launch adds `[host_ports]` entries to a session that is already running or stopped;
- what happens to entries that disappear from the configuration, and to MCP endpoints that appear, while a session
  lives;
- the read-only `.agents-safe` directory that keeps an agent from widening the session's access by mistake;
- the changes this needs in the relay, the lease protocol, `serve`, the creation fingerprint, and the image.

The channel, the relay sidecar, and the container listeners stay owned by
[Host MCP Access](host-mcp-forwarding.md). The `[host_ports]` section, the built-in port, and `--no-host-ports` stay
owned by [Host Port Forwarding](host-port-forwarding.md). This document changes the reuse rules of both; section 10
lists every statement it replaces.

## Purpose and Intent

### Problem

The forwarded set is fixed when the session container is created. A developer who works with Codex or Claude in a
session and then wants to give the agent a new host tool, or to start Cline next to it, edits `[host_ports]` and
gets a fingerprint mismatch. The only way forward is to end the session.

Ending the session is expensive. The session may hold nested Docker images and containers that took a long time to
pull and start, and a running agent with its context.

### Worked Example

Before:

```text
terminal A:  codex-safe          -> session created, forwards host_ports:ollama -> localhost:11434
             (edit common.toml: add stratallm = 4000)
terminal B:  cline-safe          -> refused: creation fingerprint mismatch, finish the active session first
```

After:

```text
terminal A:  codex-safe          -> session created, forwards host_ports:ollama -> localhost:11434
             (edit common.toml: add stratallm = 4000)
terminal B:  cline-safe          -> Adding host endpoints to the running session: host_ports:stratallm -> localhost:4000
                                    warning: the relay was restarted; open forwarded connections were closed
                                    Forwarding host endpoints: host_ports:ollama -> localhost:11434
                                    Forwarding host endpoints: host_ports:stratallm -> localhost:4000
terminal A:  (Codex keeps running; localhost:4000 now answers inside the container)
```

A port removed from the configuration stays forwarded until the session restarts:

```text
             (edit common.toml: remove stratallm)
terminal C:  agents-safe -- true -> warning: localhost:4000 is no longer configured; it stays forwarded until the
                                    session restarts
```

### Chosen Shape

- Any launch applies the change: `codex-safe`, `claude-safe`, `cline-safe`, and `agents-safe` resolve the set as
  today. When the session lacks some of it, the launch adds the missing entries before its command starts. There is
  no separate command; `agents-safe -- true` applies a change without starting an agent.
- Growth only: a launch never removes an entry from a live relay. A removed entry produces one warning per launch.
- Relay rebuild: the launch replaces the relay sidecar with one that serves the larger set. This reuses the existing
  sidecar recovery path.
- The relay tells `serve` the set: on every lease the relay sends its endpoint list, and `serve` opens the listeners
  it does not have yet. A rebuilt relay and a restarted session therefore converge on one list.
- Channel by default: every session gets a channel and a relay unless forwarding is disabled, so a session that
  started with an empty set can grow.
- Only `[host_ports]` grows a session: a new MCP endpoint in a product configuration waits for a new session.
- Read-only launcher configuration: the active worktree's `.agents-safe` directory is mounted read-only in the
  session.

### Success Criteria

- A port added to `[host_ports]` answers inside a running session after one more launch, and the session container
  keeps its ID, its nested Docker state, and its running commands.
- A session created with an empty `[host_ports]` section and no MCP endpoints can grow.
- A session created with `--no-host-ports` cannot grow; enabling forwarding still needs a new session.
- An entry removed from the configuration is never silently kept: each launch names it.
- An added entry is printed before the command starts, so a widened boundary is never silent.
- The relay dials only what a host launcher passed to it, and every addition is printed by that launcher.
- An agent that edits files it can reach cannot grow the session's forwarded set by mistake.

### Tradeoff

A rebuild closes every open connection through the relay: an MCP stream of a running agent, or a streamed model
response. The agent must reconnect. Growth is rare and the developer starts it, so this cost is accepted.

Approaches considered:

- Rebuild the relay with the larger set (chosen): the least new code, built on the sidecar recovery that exists.
- Extend the live relay through a control socket that only the host can reach: no connection is closed, but it
  needs a new relay control protocol. Recorded as tech debt TD-9.
- One more relay per growth step: no connection is closed, but `serve` must hold one lease per relay, and recovery
  and cleanup multiply with the number of sidecars.

The control path must not go through the channel. The session mounts the channel directory read-write, so an agent
can connect to `control.sock` or write any file there. Whatever the relay dials on the host must come only from the
launcher.

## Contract

### 1. Growth on Launch

Every launch that joins or restarts a session computes the relay's set with one formula:

```text
relay set = retained set + growable entries
```

- Retained set, sidecar running: the `agents-safe.host-mcp` label of the session's relay sidecar.
- Retained set, no sidecar (lost, or the session stopped): the entries of the session container's
  `agents-safe.host-mcp` label, which holds the set recorded at creation, that the launch still resolves from any
  source, MCP endpoints included. This intersection can only drop creation entries; it never admits a new one.
- Growable entries: the entries the launch resolves from `[host_ports]`, or the built-in port when neither file has
  the section. The session cannot write either source (section 9).
- Added: growable entries that the retained set lacks.

Discovered MCP endpoints never enter the formula of a joining or restarting launch. MCP endpoints enter a session
only at its creation.

The outcomes:

- Nothing added, sidecar running: the launch behaves as today.
- Nothing added, no sidecar: the sidecar is recreated with the relay set.
- Something added: the launch replaces the sidecar with one that serves the relay set, waits for the channel, prints
  the added entries, and prints one warning that open forwarded connections were closed.
- Removed: for each entry of the retained set that the launch no longer resolves, one warning with its address:
  `warning: <address> is no longer configured; it stays forwarded until the session restarts`. The entry stays in the
  relay set.
- New MCP endpoint: for each discovered MCP endpoint that the retained set lacks, one warning:
  `warning: MCP endpoint <names> -> <address> is forwarded only in a new session`. For an endpoint whose host is
  `localhost` it appends `; add its port to [host_ports] to forward it now`. For `127.0.0.1` or `::1` it appends
  `; add its port to [host_ports] to forward it now and remove that entry before the next new session`, because the
  `localhost` entry and the MCP endpoint need one listener and a new session cannot be created with both. A
  `[host_ports]` entry is a `localhost` endpoint and does not reach another loopback address. No hint is
  appended when a relay entry already holds a loopback listener of the port, because the `localhost` entry it asks for
  would collide with that entry and fail every later launch. An endpoint is not
  reported when every one of its listener sockets is claimed by an entry of the relay set, retained or added, such as
  `127.0.0.1:4000` against a `localhost:4000` entry on its IPv4 socket: it is forwarded already or about to be. The
  test is on the listener, not on the address text.
- Messages: an added entry prints `Adding host endpoints to the running session: <names> -> <address>`, one line per
  entry, and then `warning: the relay was restarted; open forwarded connections were closed`. An entry without names,
  such as a retained entry that is no longer configured, is printed as its address alone, in these lines and in the
  banner. The banner `Forwarding host endpoints: ...` follows with the whole relay set.

A sidecar that is lost, and a session that stops, drop the sidecar label. The next launch rebuilds the relay from the
creation entries it still resolves and its growable entries. Every entry removed from the configuration, whether it
was there at creation or added later, is therefore gone after a restart. This is how a removal takes effect without
a new session.

A launch with `--force-exec` and a fingerprint mismatch never grows the set and keeps today's behaviour. A forced
restart of a stopped session rebuilds the relay from the creation set only: the endpoints recorded in
`agents-safe.host-mcp`, with no entry added or dropped.

A restart of a stopped session prints `Adding host endpoints to the running session: ...` for each entry added since
creation, after the relay is rebuilt and before the command starts, and does not print the relay-restart warning,
because a stopped session has no open connections to close. The banner follows.

Product configurations are mounted read-write, because the agents rewrite them, so an agent can add an MCP server to
them. Letting such an entry grow a live session would let an agent widen the session's host access with one more
host launch.

### 2. Collisions and Bind Failures

At session creation, collision rules are those of [Host Port Forwarding](host-port-forwarding.md), applied to the
whole resolution.

A joining or restarting launch checks only the relay set:

- Explicit entry: an added `[host_ports]` entry that needs a listener owned by another entry of the relay set fails
  preflight with the named collision, when any entry that holds one of its listeners is still configured. The
  session is not changed.
- Retained entry no longer configured: an added entry whose listeners are all held by such entries is skipped with
  one warning naming both addresses, the first holder when several hold it:
  `warning: <added address> is not forwarded: <held address> holds its listener until the session restarts`. Failing here would block every later launch for an entry the developer already removed. The added entry
  is forwarded after the session restarts.
- Built-in port: omitted with the existing warning, `warning: built-in host port ollama (localhost:11434) is not
  forwarded: <cause>`.
- New MCP endpoints are not in the relay set, so they never cause a collision error in a live session. Discovery
  deduplicates but does not check collisions: two discovered endpoints that need one listener, within one product or
  across products, fail a new session's creation and are only warned about as new MCP endpoints when a launch joins.

Bind failures are tracked per listen address, not per entry:

- Bootstrap: as today. A failed address fails bootstrap, except a derived `localhost` leg whose address family is
  unavailable, which is skipped. Creation validates the whole merged set, discovered endpoints included, and reports the
  collision before any image build.
- Live growth: an address of an added entry that fails because a process inside the session already uses it does
  not fail the launch, because the session already holds work. Addresses that bound stay bound, also when another
  leg of the same `localhost` entry failed.
- Report: `serve` reports each failed address (section 6), and the launch prints one warning per failed address:
  `warning: host endpoint address <address> is not bound inside the session: <error>`.
- Retry: `serve` retries a failed address in the background and reports each change. A later launch warns only while
  an address is still unbound.
- Unavailable family: a `localhost` leg skipped for this reason is reported on the wire with the state `skipped`, and
  never retried, as today. The launcher never prints a warning for `skipped`: the leg is derived, not requested.

### 3. Sessions That Cannot Grow

- Forwarding disabled: `--no-host-ports`, `common.no_host_ports`, or an omitted `host_mcp_channel` mount role. The
  session gets no channel and no relay. The fingerprint records the resolved "forwarding disabled" value, so a launch
  that enables forwarding is a mismatch.
- No usable channel directory at creation (no valid `XDG_RUNTIME_DIR`, or a socket path over the limit):
  - explicit entries in the resolution: the launch fails, as today, and the message names `--no-host-ports`. The
    socket-path check always includes one endpoint-length socket name, also for an empty set, so a session that gets a
    channel can always grow;
  - empty set or the built-in port only: the session is created without a channel, and the launch prints `warning: no
    host port channel is available; this session cannot forward ports added later`.
- Joining a session without a channel: a launch with growable entries the session lacks prints one warning that
  names them and says that the session must be recreated: `warning: <names> -> <address> not forwarded: this session
  has no host port channel and must be recreated to forward it`. Several entries are joined with `; ` and the message
  ends with `to forward them`. Its command still starts.
- A session whose image predates this design: section 8.

### 4. Channel and Relay for an Empty Set

- Channel: created for every session with forwarding enabled when a usable channel directory exists, whatever the
  set holds.
- Relay: created with the session even for an empty set. It binds no endpoint socket, binds `control.sock`, and takes
  the lease. This keeps one lifetime and cleanup rule for every channel.
- Labels: `agents-safe.host-mcp` is `absent` only for a session without a channel. An empty set with a channel is
  recorded as an empty list.

### 5. Socket Names

An endpoint keeps its socket name for the session's life. The name is a short digest of the endpoint address,
defined once in `internal/mcpchannel`, so a relay rebuilt with a larger set, or in a different order, never points an
existing listener at another endpoint.

The launcher and the relay compute names with that one function, and the relay sends them to `serve` in the lease
list. `serve` never derives a name from an address. The relay command line keeps its `--endpoint HOST:PORT` form.

### 6. Lease Protocol

The lease carries the endpoint list from the relay to `serve`, and bind status back:

1. `serve` connects to `control.sock` and sends its role byte.
2. The relay sends the endpoint list: for each endpoint its socket name and its container listen addresses.
3. `serve` binds the listeners it does not have, keeps the ones it has, and sends the status of every listen
   address: `bound`, `failed` with the error, or `skipped` for an unavailable address family. Section 2 defines which
   failures are fatal. A fatal bootstrap failure sends no status: `serve` closes the lease and fails bootstrap.
4. `serve` sends a new status whenever a background retry changes it.
5. The relay answers a probe with `Ready` only after the first status. The probe reply carries the latest status: the
   reply byte is `S`, followed by one status frame. The launcher still accepts the earlier bare `R` byte.

After the role byte, the lease and the probe reply carry newline-delimited JSON frames. The launcher reads the status
from the probe, prints one warning per `failed` address, and never prints one for `skipped`.

`serve` keys its listeners by the canonical listener socket, the same form the launcher uses to detect collisions:
`[0:0:0:0:0:0:0:1]:4000` and `[::1]:4000` are one listener. Status reports the spelling the latest list uses. A
listener dials the socket of the entry that owns its address in the
latest list. When an entry leaves the set (section 1) and another entry with the same address joins, for example
`127.0.0.1:4000` from an MCP server replaced by `[host_ports] tool = 4000`, the existing listener moves to the new
entry's socket; it is not a bind failure. An address that leaves the list keeps its listener and loses its status;
when it returns, the reused listener is reported `bound` again.

The list replaces `AGENTS_SAFE_HOST_MCP` as the source of the set. The environment variable keeps only the channel
location. At bootstrap `serve` still takes the lease, receives the list, and binds before it opens the manager
listener, so the first wrapper's acknowledgement keeps its meaning.

`serve` never closes a listener when no entry owns its address. Such a listener closes each accepted connection and
logs it.

Any process in the session can connect to `control.sock` and act as the lease holder. Such a peer can make `serve`
open listeners inside the container, which the session's root user can do anyway, and it can send a false status, so
a status proves nothing against the session itself. It cannot change what the relay dials, because the relay takes
its endpoints only from its command line.

### 7. Creation Fingerprint

The endpoint list leaves the creation fingerprint. The `no_host_ports` input becomes "forwarding disabled", as
defined in [section 3](#3-sessions-that-cannot-grow). The fingerprint schema version is bumped, so every session
created by an earlier launcher is a mismatch once after the upgrade. The project bumped the version the same way
before.

### 8. Image Compatibility

The lease protocol of this design is not compatible with an earlier image. The default image is a locally built,
mutable tag, so a new launcher can meet an image built before this design.

- Label: the image carries `agents-safe.channel-protocol` with the protocol version. Derived project images inherit
  it from the base image.
- Creation: the launcher reads the label of the resolved image. A missing or older value fails the launch before
  any container is created: `image "<reference>" does not declare agents-safe.channel-protocol 2; rebuild it (make
  docker-build)`. The check runs only for a session that gets a channel.
- Legacy session: a session created by an earlier launcher has a fingerprint of an earlier schema, so only
  `--force-exec` reaches it. Such a launch joins a running legacy session, prints the mismatch warning, and leaves
  its relay untouched and unprobed. A legacy session is never grown.
- Stopped legacy session: `--force-exec` can restart it. The launcher rebuilds the sidecar from the session's own
  image, which holds the legacy relay, with the endpoints recorded in `agents-safe.host-mcp`. The command line of
  the relay is unchanged, so the legacy relay and the legacy `serve` speak their own protocol to each other, as
  before this design, and nothing grows or is probed. The creation-set-only rebuild of section 1 applies only under
  `--force-exec` with a fingerprint mismatch.

### 9. Read-only Launcher Configuration

The session mounts the active worktree read-write, and the launcher's own configuration lives inside it. An agent
that edits `[host_ports]`, mounts, or the project `Dockerfile` while it works on the repository changes what the next
host launch does. With growth that edit would reach the live session.

The launcher therefore mounts the active worktree's `.agents-safe` directory read-only:

- Target: the same absolute path as the directory on the host, so the files read inside the session are the files
  the launcher reads.
- Absent directory: the launcher creates an empty `.agents-safe` directory on the host, owned by the invoking user,
  and mounts it. Without it an agent could create the directory in the writable worktree. A restart of a stopped
  session creates it again before `docker start`: the empty directory is untracked, so `git clean -fd` on the host
  removes it while the session is stopped, and Docker cannot start on a missing bind source. A join does not create it.
- Linked worktree: the primary checkout is already read-only as a whole, so its `.agents-safe` needs no mount of
  its own.
- Fingerprint: the mount is part of the mount plan and therefore of the creation fingerprint.

Consequences:

- A Git operation in the session that writes into `.agents-safe`, such as a checkout of a branch with another
  `common.toml`, fails. The developer runs it on the host.
- `git clean -fd` in the session cannot remove the mount point and reports an error in every repository that has no
  `.agents-safe` of its own. On the host it removes an empty `.agents-safe`, which the next cold create or restart
  creates again.
- `agents-safe init` and every edit of the launcher configuration happen on the host, as they do today.

This guards against mistakes, not against a hostile agent. [Safe Environment](agents-safe.md#boundaries-and-non-goals)
protects against accidental or erroneous agent access and does not promise to protect the project, the common Git
directory, or the product homes from an agent. A hostile agent has shorter paths to the host, such as a Git hook or
a command in the shared Codex configuration. Configured mounts that expose `.agents-safe` at another path, linked
worktrees nested in a regular checkout, and bypasses of the read-only mount by the session's root user are therefore
not addressed.

### 10. Changes to Other Contracts

The implementation updates these documents in the same change:

- [Host MCP Access](host-mcp-forwarding.md):
  - section 2: socket names are digests, not `e<index>.sock`;
  - section 3: `AGENTS_SAFE_HOST_MCP` carries the channel location; the list arrives over the lease; during live
    growth an occupied address is reported and retried instead of failing `serve`;
  - section 4: the lease carries the list and status; readiness also means that `serve` reported its status; a
    relay may serve zero endpoints;
  - section 5: reuse no longer compares the endpoint set; the relay set formula of section 1 replaces "rebuilds a
    dead or removed sidecar from the launch's own set"; an empty set still gets a channel; editing a product
    configuration during a session still does not change it, but editing `[host_ports]` does;
  - invariants: "The forwarded endpoint set is fixed at container creation and can never be extended by
    `docker exec`" and "A running container is reused only when its creation-time fingerprint covers the same
    host-MCP policy and endpoint set".
- [Host Port Forwarding](host-port-forwarding.md):
  - Tradeoff: "A changed list needs a new session";
  - section 4: the forwarded set is no longer fixed at creation;
  - section 5: the no-channel warning adds that the session cannot grow;
  - invariant: "The forwarded set of a session does not change after the container is created";
  - "Trust boundary of the launcher configuration": both files are no longer writable from the session;
  - success criterion: `--no-host-ports` still yields no relay, but an empty set now has one.
- [Project Launcher Configuration](project-launcher-configuration.md): the parameter classes and fingerprint inputs
  (endpoints are no longer a creation-time input; "forwarding disabled" replaces `no_host_ports`), the conditional
  channel mount, and the configuration mutability rules.
- [Safe Environment](agents-safe.md):
  - mount plan: the read-only `.agents-safe` mount, and its creation as a second bind-source exception next to the
    worktree registry;
  - persistent-session restart: the relay is rebuilt with the formula of section 1;
  - "Local project-configured mounts": the launcher configuration is no longer writable from the session.

## Invariants

- A launch never removes an entry from a live relay.
- The relay dials only endpoints that a launcher passed on its command line.
- A joining or restarting launch adds only `[host_ports]` entries and the built-in port.
- An added entry is printed before the launch's command starts.
- A launch that adds entries never replaces the session container.
- An endpoint's socket name does not change while the session lives.
- A session with forwarding disabled never gets a channel.
- The active worktree's `.agents-safe` directory is read-only at its own path inside the session.
- A launcher never runs this protocol against an image that does not declare it.

## Boundaries and Non-Goals

- No live removal: an entry leaves the relay only when the session restarts or is recreated.
- No live relay extension: connections are closed on growth. See TD-9.
- No new command: growth happens on a launch.
- No confirmation: growth needs no prompt or flag. The banner is the notice.
- One developer: two launches that start, join, or grow one session at the same moment are not coordinated. A launch
  can then fail, or an added port can need one more launch. A session that a growing launch tears down in that race
  was just created and holds no work yet.
- Product configurations stay writable: an agent can add a loopback MCP server to the Codex, Claude, or Cline
  configuration, and a new session forwards it. This predates this design and is tech debt TD-10.
- Running agents keep their MCP configuration: an agent that is already running does not read its configuration
  again. A host port is usable at once.
- Hostile agents: see the end of section 9.

## Test Plan

Unit tests:

- Relay set: retained set plus growable entries for a running session, a missing sidecar, and a stopped session; a
  forced restart uses the creation set only.
- Restart removal: a creation entry that is no longer configured, from `[host_ports]` or from MCP discovery, is
  dropped when the relay is rebuilt without a sidecar; a creation entry still configured is kept.
- Growable entries: a `[host_ports]` entry and the built-in port are added; a new MCP endpoint is warned about and
  never added, also when the sidecar is missing. The `[host_ports]` hint appears only for a `localhost`,
  `127.0.0.1`, or `::1` endpoint whose port no relay entry holds; the last two add the instruction to remove the entry
  before the next new session.
- Removal: a retained entry that is no longer configured is warned about by address and stays.
- Collisions: an added entry that collides with a configured entry fails without touching the session; one that
  collides with an unconfigured retained entry is skipped with a warning; a new MCP endpoint that collides, also with
  another discovered endpoint, causes no error at a join and fails a cold create. A new MCP endpoint whose listeners
  are all claimed by a relay entry is not reported.
- No channel: explicit entries fail at creation; the built-in port alone creates a session without a channel and a
  warning; a later launch with growable entries warns and starts its command.
- Fingerprint: two resolutions that differ only in endpoints produce the same fingerprint; each way to disable
  forwarding changes it.
- Socket names: stable for one address and distinct for the addresses of one set.
- Image label: creation fails for an image without it; a legacy session gets today's relay command line.
- Socket-path limit: an empty set fails the check exactly where one endpoint does.
- Mount plan: the active worktree gets a read-only `.agents-safe` mount, and an absent directory is created on a cold
  create and on a restart, but not on a join.
- Relay: starts with zero endpoints, binds `control.sock`, sends the list on each lease, and answers probes with the
  latest status.
- `serve`: binds new entries from a second list, keeps existing listeners, reports a failed address, reports the
  change after a background retry binds it, and closes connections on a listener whose entry is missing.
- Partial `localhost` growth: one leg occupied, the other free; the free leg serves, the occupied leg is reported and
  retried. At bootstrap the same case fails, as today.
- Fatal bootstrap: an occupied leg at bootstrap closes the lease without a status, and a probe never answers `Ready`.
- Respelled address: an address listed as `[0:0:0:0:0:0:0:1]:4000` and then as `[::1]:4000` keeps its one listener.
- Returning address: an address that leaves the list and returns is reported `bound`.
- Address handover: after a sidecar loss, an MCP entry on `127.0.0.1:4000` replaced by `[host_ports] tool = 4000`
  keeps the existing listener, which now dials the new socket.

Sysbox smoke tests:

- Grow a running session: start a session, start a nested container, add a port to `common.toml`, launch again.
  The port answers inside the session, and the session ID and the nested container are unchanged.
- Grow from an empty section: a session created with an empty `[host_ports]` reaches a port added later.
- Removal: remove the port and launch again; the warning names it and the port still answers.
- `--no-host-ports` session: adding a port is a fingerprint mismatch.
- New MCP endpoint: add a loopback MCP server to the Codex configuration and launch again; the session does not
  forward it and the warning names it.
- Read-only configuration: inside the session, writing to the worktree's `.agents-safe` fails. A worktree without
  `.agents-safe` gets an empty read-only one.

## Related Design

- [Host MCP Access](host-mcp-forwarding.md)
- [Host Port Forwarding](host-port-forwarding.md)
- [Project Launcher Configuration](project-launcher-configuration.md)
- [Safe Environment for Running Agents](agents-safe.md): the mount plan that section 9 extends
