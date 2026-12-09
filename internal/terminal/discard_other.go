//go:build !(linux && (amd64 || arm64))

package terminal

// discardInput does nothing where the TCFLSH request value is not known to be the generic Linux one.
func discardInput(uintptr) {}
