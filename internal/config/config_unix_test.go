//go:build unix

package config

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLoadRejectsFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pipe.toml")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(fifo)
	if err == nil {
		t.Fatal("want an error for a FIFO")
	}
	if !strings.Contains(err.Error(), fifo) || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("err = %v, want file path and regular file error", err)
	}
}
