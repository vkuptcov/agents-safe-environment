# Terminal detection

Provides Linux terminal predicates and input control shared by the host launcher and the container-side command
wrapper.

## Non-test files

- `terminal.go` — detects whether an `io.Reader` is attached to a terminal and discards a terminal's pending input.
- `discard_linux.go` — flushes a terminal's input queue on Linux amd64 and arm64.
- `discard_other.go` — leaves pending input alone on other platforms.
