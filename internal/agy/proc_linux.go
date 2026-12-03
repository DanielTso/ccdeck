//go:build linux

package agy

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const (
	maxProcCommBytes    = 64
	maxProcCmdlineBytes = 4096
	maxProcStatBytes    = 4096
)

func (systemProcessFinder) Find() (agyProcess, bool) {
	return findAgyProcessIn("/proc")
}

func findAgyProcessIn(procDir string) (agyProcess, bool) {
	ents, err := os.ReadDir(procDir)
	if err != nil {
		return agyProcess{}, false
	}

	pids := make([]int, 0, len(ents))
	for _, e := range ents {
		if e.Type()&fs.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		pids = append(pids, pid)
	}
	slices.Sort(pids)

	for _, pid := range pids {
		if isAgyPID(procDir, pid) {
			return agyProcess{PID: pid, Name: "agy"}, true
		}
	}
	return agyProcess{}, false
}

func isAgyPID(procDir string, pid int) bool {
	pidDir := filepath.Join(procDir, strconv.Itoa(pid))

	info, err := os.Lstat(pidDir)
	if err != nil || !info.IsDir() {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	euid := os.Geteuid()
	if !ok || euid < 0 || st.Uid != uint32(euid) {
		return false
	}

	if stat, err := readProcBounded(filepath.Join(pidDir, "stat"), maxProcStatBytes); err == nil {
		if idx := bytes.LastIndexByte(stat, ')'); idx >= 0 && idx+2 < len(stat) {
			switch stat[idx+2] {
			case 'Z', 'X', 'x':
				return false
			}
		}
	}

	if comm, err := readProcBounded(filepath.Join(pidDir, "comm"), maxProcCommBytes); err == nil {
		if i := bytes.IndexByte(comm, 0); i >= 0 {
			comm = comm[:i]
		}
		if strings.TrimSpace(string(comm)) == "agy" {
			return true
		}
	}

	if cmdline, err := readProcBounded(filepath.Join(pidDir, "cmdline"), maxProcCmdlineBytes); err == nil {
		if i := bytes.IndexByte(cmdline, 0); i >= 0 {
			cmdline = cmdline[:i]
		}
		argv0 := strings.TrimSpace(string(cmdline))
		if argv0 != "" && filepath.Base(argv0) == "agy" {
			return true
		}
	}

	return false
}

func readProcBounded(path string, maxBytes int64) ([]byte, error) {
	f, _, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only
	return io.ReadAll(io.LimitReader(f, maxBytes))
}
