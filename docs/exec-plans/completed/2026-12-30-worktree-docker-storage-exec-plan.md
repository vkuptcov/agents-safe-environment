# Worktree Docker Storage

- Status: completed
- Created: 2026-12-30
- Design: [Inner Docker contract](../../design-docs/agents-safe.md#6-inner-docker-contract)
- Scope:
  - Git discovery, launcher configuration, storage identity and labels.
  - Launcher tests, Sysbox storage and parallel worktree scenarios.
  - CLI help, README, architecture and launcher design docs.

## Objective

Keep the same nested Docker state when a developer switches branches inside a worktree.
Give sibling worktrees independent storage by default.

## Done Criteria

- All launchers default to `worktree` and reject `branch`.
- A checkout or detached HEAD alone leaves the volume and creation fingerprint unchanged.
- Separate worktree paths and UIDs select independent volumes.
- Project and shared storage retain their existing names and sharing behavior.
- A changed volume or mode still prevents normal reuse.

## Current Baseline

Session lookup uses the host UID and worktree path. Default Docker storage uses the primary path and branch,
so changing branches makes an otherwise matching running or kept session incompatible.

## Implementation Decisions

- Use the canonical worktree path for the default volume name and owner label.
- Give worktree volumes a distinct prefix to separate them from project volumes in a primary checkout.
- Preserve the storage format and the scope and volume fields of the creation fingerprint.

## Phases

### Phase 1. Storage resolution
Purpose: Keep default state local to the worktree across Git operations.
Status: done
Done when: Git discovery, CLI options, labels and reuse checks agree on worktree ownership.

1. Cover branch changes, path isolation, mode validation and unchanged scope behavior.
2. Replace branch storage, remove branch discovery and simplify diagnostics.
3. Run focused tests.

### Phase 2. Integration and documentation
Purpose: Verify storage reuse and explain the change to users.
Status: done
Done when: The smoke scenario covers checkout changes and the documented checks have recorded outcomes.

1. Exercise checkout changes and verify separate volumes in concurrent worktrees.
2. Update the public and subsystem contracts.
3. Run the required gates and record any host limitations.

## Validation Gates

- Focused Go tests pass for Git discovery, launch planning, launcher reuse and configuration.
- `make test` and `make lint` pass.
- `make test-smoke-go` verifies Sysbox storage persistence on a compatible host.
- `make check-docs` and `git diff --check` pass.

## Risks and Constraints

- Branches in one worktree share state including databases. Separate worktrees isolate them.
- Existing configurations that specify `branch` need that setting removed or changed.

## Out of Scope

Moving worktrees, migrating or pruning old volumes, and changing running containers.

## Progress Notes

- 2026-12-30. Confirmed the branch lookup serves only nested Docker storage.
- 2026-12-30. Reproduced a fingerprint change on checkout and detached HEAD. The regression and package tests
  passed after switching the volume owner to the worktree.
- 2026-12-30. Verified the generated TOML and checked all five launchers for help text and rejection of `branch`.
- 2026-12-30. Observed an uncollected parallel worktree volume in the Go cache smoke test. Both parallel cache
  probes now inspect the extra worktree's volume to verify isolation and register it for cleanup.
- 2026-12-30. `make test`, `make lint`, `make check-docs` and `git diff --check` passed. Both storage tests
  and both concurrent cache worktree tests passed on Sysbox with the final assertions.
- 2026-12-30. Ran `make -o docker-build test-smoke-go` with rebuilt launchers and the installed image to avoid
  updating shared executables during active sessions. Of 38 tests, 34 passed and two skipped because the
  credentialed test was disabled and port 11434 was occupied.
- 2026-12-30. Both remaining failures reproduced separately on unmodified `288c4d7`. In
  `TestSysboxCodexProductLaunch`, Codex required login before printing the sentinel model. In
  `TestSysboxKeptContainerRestarts`, Docker failed to copy a stale PID file into the stopped container's
  `/var/run`. The storage scenario independently verified restart and replacement with persistent data.
- 2026-12-30. Cleanup pass. The running-session branch switch moved from its own storage smoke test into
  `TestSysboxLinkedWorktreeGo`, and the launchers now share one copy of the launch flag help. `make test` and
  `make lint` passed. The implementation review then ran `TestSysboxLinkedWorktreeGo` and
  `TestSysboxDockerStorageSurvivesReplacement` on Sysbox, and both passed.
- 2026-12-30. Restored the volume label assertions in `TestSysboxDockerStorageSurvivesReplacement` after review.
  The test passed on Sysbox with checks for the storage scope, worktree path and absence of the branch label.
- 2026-12-30. The owner accepted the implementation and closed the plan.
