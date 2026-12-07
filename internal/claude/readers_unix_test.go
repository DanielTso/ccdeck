//go:build unix

package claude

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestFIFORejectionWithoutHanging(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}

	sessDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "10.json"), []byte(`{"pid":10,"sessionId":"s-real","status":"idle","updatedAt":1000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(sessDir, "20.json"), 0o600); err != nil {
		t.Fatal(err)
	}

	tailFIFO := filepath.Join(dir, "pipe.jsonl")
	if err := syscall.Mkfifo(tailFIFO, 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		if f, _, err := OpenRegular(fifo); err == nil {
			_ = f.Close()
			t.Error("OpenRegular(FIFO): want error")
		}
		if _, err := readFileBounded(fifo, 1024); err == nil {
			t.Error("readFileBounded(FIFO): want error")
		}
		regs, err := ReadRegistry(sessDir, fakeProcs{10: "", 20: ""})
		if err != nil {
			t.Errorf("ReadRegistry with FIFO: %v", err)
		}
		if len(regs) != 1 || regs[0].SessionID != "s-real" {
			t.Errorf("ReadRegistry with FIFO = %+v, want only s-real", regs)
		}
		var r recorder
		if _, err := NewTailer(tailFIFO, 0).Read(&r); err == nil {
			t.Error("Tailer.Read(FIFO): want error")
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("FIFO rejection hung")
	}
}
