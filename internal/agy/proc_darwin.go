//go:build darwin

package agy

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const psProcTimeout = time.Second

func (systemProcessFinder) Find() (agyProcess, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), psProcTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-xo", "pid=,state=,comm=").Output()
	if err != nil {
		return agyProcess{}, false
	}
	return parseDarwinAgyPS(out)
}

func parseDarwinAgyPS(out []byte) (agyProcess, bool) {
	var pids []int
	for _, rawLine := range bytes.Split(out, []byte{'\n'}) {
		line := strings.TrimSpace(string(rawLine))
		if line == "" {
			continue
		}
		pidStr, rest, ok := cutField(line)
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(pidStr)
		if err != nil || pid <= 0 {
			continue
		}
		state, comm, ok := cutField(rest)
		if !ok || strings.ContainsAny(state, "ZX") {
			continue
		}
		if filepath.Base(strings.TrimSpace(comm)) == "agy" {
			pids = append(pids, pid)
		}
	}
	if len(pids) == 0 {
		return agyProcess{}, false
	}
	slices.Sort(pids)
	return agyProcess{PID: pids[0], Name: "agy"}, true
}

func cutField(s string) (field, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	i := strings.IndexAny(s, " \t")
	if i <= 0 {
		return "", "", false
	}
	return s[:i], strings.TrimLeft(s[i:], " \t"), true
}
