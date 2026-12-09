# File permission test helpers

Changes file permissions for tests that need a write to fail, and skips them where permissions do not stop writes.

## Non-test files

- `fsperm.go` — makes a directory read-only for the test.
