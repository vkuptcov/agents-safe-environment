# Readable session container names

- Status: in review
- Created: 2026-12-10
- Design: [Safe environment](../../design-docs/agents-safe.md)
- Scope: launch plan, Docker session lifecycle and diagnostics, smoke harness, runtime documentation

## Objective

Identify the project and branch in Docker container listings while preserving one session per worktree and host UID.

## Done Criteria

- New names include the primary checkout directory (24 characters), branch prefix (16), and random suffix (3).
- Linked worktrees use the primary checkout directory so branch names in worktree paths do not repeat.
- Launch and show find existing sessions by identity labels, including stopped persistent sessions.
- Concurrent local launches share one session. A name conflict with another container retries with a fresh suffix.

## Current Baseline

Launcher and show inspect a name derived from UID and worktree path. Docker name uniqueness coordinates first creates.

## Implementation Decisions

- Look up candidates by managed, path, and UID labels, then revalidate ownership through Docker inspect.
- Keep the worktree key for host-side locking. Release the lock before running the user's command.
- Compute the readable name prefix in launch planning; the launcher appends only the random suffix.

## Phases

### Phase 1 — Naming and lookup

Purpose: Give new sessions readable names and retain access to existing sessions.
Status: done
Done when: Docker create receives the new name and show prints the name Docker reports.

1. Exercise creation and discovery with focused launcher tests.
2. Carry Git identity through launch planning and update Docker discovery, collision handling, and serialization.
3. Move smoke harness discovery to session labels.

### Phase 2 — Documentation and validation

Purpose: Keep the runtime contract and verification gates current.
Status: done
Done when: Required suites pass or documented environment limits identify the missing runtime proof.

1. Update runtime naming, upgrade, and concurrency documentation.
2. Run focused tests, repository gates, and Sysbox smoke when the runtime is available.

## Validation Gates

- `go test ./internal/launcher/...` passes.
- `make test`, `make lint`, and `make check-docs` pass.
- On a Sysbox-capable host, the smoke suite verifies session discovery and concurrency.

## Risks and Constraints

- Name truncation can yield the same prefix for unrelated projects. Docker rejects full-name collisions.
## Out of Scope

- Renaming existing containers, relay sidecars, and volumes.
- Compatibility with sessions and launchers that use the `agents-safe-<project key>` name. The owner removes
  old containers and reinstalls all launchers.

## Progress Notes

- 2026-12-10 — Agreed on the format and the primary checkout as the project name source.
- 2026-12-10 — Implemented naming, label-based discovery, and the per-worktree lock. The launcher and smoke test
  modules pass `make test`, and `make lint` reports zero issues.
- 2026-12-10 — A local Docker check confirmed `agents-safe show` selects a non-running container by exact labels,
  including a worktree path with spaces. Real Sysbox smoke is blocked because `sysbox-runc` is unavailable.
- 2026-12-10 — Owner dropped compatibility with old session names. Removed the old-name fallback; launcher tests
  now discover sessions through the label lookup.
- 2026-12-10 — Simplify pass: the name prefix moved to `launchplan`, the suffix uses `crypto/rand.Text`, and
  label checks that the lookup filter already guarantees were removed from `show`.
