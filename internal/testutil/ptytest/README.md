# Pseudo-terminal test helpers

Opens Linux pseudo-terminal pairs for tests that need a real terminal file, such as terminal detection and the
launcher's wait for Enter, without a dependency.

## Non-test files

- `ptytest.go` — opens a controller and terminal pair and reports the input queued on a terminal.
