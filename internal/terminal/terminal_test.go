package terminal

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/vkuptcov/agents-safe-environment/internal/testutil/ptytest"
)

func TestTerminalHelpersRejectNonTerminalStreams(t *testing.T) {
	t.Parallel()
	if IsTerminal(bytes.NewReader(nil)) {
		t.Fatal("IsTerminal() accepted a non-file reader")
	}
}

func TestTerminalHelpersRejectDevNull(t *testing.T) {
	t.Parallel()
	file, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer file.Close()

	if IsTerminal(file) {
		t.Fatal("IsTerminal() accepted a non-terminal character device")
	}
}

func TestDiscardInputIgnoresNonTerminalStreams(t *testing.T) {
	t.Parallel()
	reader := bytes.NewReader([]byte("kept"))
	DiscardInput(reader)
	if reader.Len() != len("kept") {
		t.Fatal("DiscardInput() consumed a non-terminal reader")
	}
	file, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer file.Close()
	DiscardInput(file)
}

// TestDiscardInputDropsQueuedTerminalInput: input typed before the call, still queued on the terminal, is gone after
// it.
func TestDiscardInputDropsQueuedTerminalInput(t *testing.T) {
	t.Parallel()
	controller, terminal := ptytest.Open(t)
	if _, err := controller.Write([]byte("typed ahead\n")); err != nil {
		t.Fatal(err)
	}
	// The line discipline queues controller writes asynchronously.
	deadline := time.Now().Add(5 * time.Second)
	for ptytest.PendingInput(t, terminal) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("typed input never reached the terminal")
		}
		time.Sleep(time.Millisecond)
	}
	DiscardInput(terminal)
	if pending := ptytest.PendingInput(t, terminal); pending != 0 {
		t.Fatalf("pending input = %d bytes after DiscardInput, want 0", pending)
	}
}
