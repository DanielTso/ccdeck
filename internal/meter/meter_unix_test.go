//go:build unix

package meter

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestReadRejectsFIFOWithoutHanging(t *testing.T) {
	dir := t.TempDir()
	r := report(t)
	if err := Write(dir, r); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "pipe-session.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := Read(fifo); !errors.Is(err, errFormat) {
			t.Errorf("Read(FIFO): err = %v, want errFormat", err)
		}
		got, err := ReadDir(dir)
		if err != nil {
			t.Errorf("ReadDir with FIFO: %v", err)
		}
		if len(got) != 1 || got[0].SessionID != id {
			t.Errorf("ReadDir with FIFO = %+v, want only %s", got, id)
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("meter.Read/ReadDir hung on FIFO")
	}
}
