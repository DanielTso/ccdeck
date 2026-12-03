//go:build linux

package agy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindAgyProcessIn(t *testing.T) {
	procDir := t.TempDir()

	writeProcFile := func(pid, name, content string) {
		t.Helper()
		dir := filepath.Join(procDir, pid)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Non-numeric dir, unrelated process with "agy" only in argv[1], and symlinked PID dir.
	if err := os.MkdirAll(filepath.Join(procDir, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeProcFile("10", "comm", "grep\n")
	writeProcFile("10", "cmdline", "/usr/bin/grep\x00agy\x00")
	writeProcFile("15", "comm", "other\n")
	if err := os.Symlink(filepath.Join(procDir, "200"), filepath.Join(procDir, "5")); err != nil {
		t.Fatal(err)
	}

	// Zombie/dead processes matching comm or cmdline must be skipped.
	writeProcFile("18", "stat", "18 (agy) Z 1 18 18 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0\n")
	writeProcFile("18", "comm", "agy\n")
	writeProcFile("19", "stat", "19 (a)gy) X 1 19 19 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0\n")
	writeProcFile("19", "cmdline", "/usr/bin/agy\x00")

	// Higher PID matching via comm, and lower PID matching via cmdline basename with live stat.
	writeProcFile("200", "comm", "agy\n")
	writeProcFile("45", "stat", "45 (MainThread (1)) S 1 45 45 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0\n")
	writeProcFile("45", "comm", "MainThread\n")
	writeProcFile("45", "cmdline", "/home/denny/.local/bin/agy\x00--prompt\x00hi\x00")

	got, ok := findAgyProcessIn(procDir)
	if !ok {
		t.Fatal("findAgyProcessIn = false, want true")
	}
	if got.PID != 45 || got.Name != "agy" {
		t.Fatalf("findAgyProcessIn = %+v, want {PID: 45, Name: agy}", got)
	}

	// Removing PID 45 leaves PID 200.
	if err := os.RemoveAll(filepath.Join(procDir, "45")); err != nil {
		t.Fatal(err)
	}
	got, ok = findAgyProcessIn(procDir)
	if !ok || got.PID != 200 || got.Name != "agy" {
		t.Fatalf("after removing 45: got %+v (ok=%v), want PID 200", got, ok)
	}

	// Removing PID 200 leaves none.
	if err := os.RemoveAll(filepath.Join(procDir, "200")); err != nil {
		t.Fatal(err)
	}
	if got, ok := findAgyProcessIn(procDir); ok {
		t.Fatalf("expected no match, got %+v", got)
	}
}
