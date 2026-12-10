# Readable session container names

- Status: completed
- Created: 2026-12-10
- Design: [Safe environment](../../design-docs/agents-safe.md)
- Scope: launch plan, Docker session lifecycle and diagnostics, smoke harness, runtime documentation

## Objective

Identify the project in Docker container listings while preserving one session per worktree and host UID.

## Done Criteria

- New names include the primary checkout directory (24 characters) and six project-key characters.
- Linked worktrees use the primary checkout directory, so the branch in a worktree path does not appear.
- Launch and show find existing sessions by identity labels, including stopped persistent sessions.
- Concurrent local launches share one session. A name conflict with a different owner stops with a diagnostic.

## Current Baseline

Launcher and show inspect a name derived from UID and worktree path. Docker name uniqueness coordinates first creates.

## Implementation Decisions

- Look up candidates by managed, path, and UID labels, then revalidate ownership through Docker inspect.
- Rely on Docker name uniqueness for concurrent first creates; no host-side lock.
- Compute the readable prefix in launch planning. Use one suffix from the project key (UID and worktree).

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
- 2026-12-10 — Replaced the random suffix with a SHA-256 fragment at the owner's request. Same-worktree
  name conflicts use the regular session reuse path.
- 2026-12-10 — Removed the host lock: the deterministic hash suffix restores Docker-name arbitration.
- 2026-12-10 — Owner removed the branch from the name. The suffix now comes from the project key, so one worktree
  and UID always prefer the same name.
- 2026-12-10 — Removed alternate suffixes. A foreign occupant of the fixed name now blocks creation.
- 2026-12-10 — Raised the suffix to six project-key characters, so that linked worktrees that share a prefix
  rarely collide.
