// Package procres samples OS process-tree CPU, memory, and process-count
// metrics for live sessions.
package procres

import (
	"bytes"
	"strconv"
	"strings"
	"time"

	"github.com/DanielTso/ccdeck/internal/core"
)

const (
	// scanTTL bounds how long a full OS process table scan is reused across
	// back-to-back Sample calls for different live sessions.
	scanTTL = 500 * time.Millisecond

	// maxTreeDepth bounds child traversal depth as a guard against deep trees.
	maxTreeDepth = 16
)

// Sampler samples live OS process-tree resource usage for a root PID.
type Sampler interface {
	Sample(rootPID int) *core.Resources
}

type procInfo struct {
	ppid      int
	startTime uint64
	rssBytes  int64
	ticks     uint64
	cpuPct    float64
}

type procKey struct {
	pid       int
	startTime uint64
}

type treeWalk struct {
	rssBytes  int64
	cpuPct    float64
	procCount int
	rootStart uint64
	nodes     map[procKey]uint64
}

type procSnapshot struct {
	procDir  string
	procs    map[int]procInfo
	children map[int][]int
	at       time.Time
	valid    bool
}

func (s procSnapshot) validAt(now time.Time, ttl time.Duration) bool {
	if !s.valid || ttl <= 0 {
		return false
	}
	elapsed := now.Sub(s.at)
	return elapsed >= 0 && elapsed < ttl
}

func buildChildren(procs map[int]procInfo) map[int][]int {
	children := make(map[int][]int, len(procs))
	for pid, p := range procs {
		if p.ppid > 0 && p.ppid != pid {
			children[p.ppid] = append(children[p.ppid], pid)
		}
	}
	return children
}

func walkTree(snap procSnapshot, rootPID int) (treeWalk, bool) {
	root, exists := snap.procs[rootPID]
	if !exists {
		return treeWalk{}, false
	}
	type node struct {
		pid   int
		depth int
	}
	visited := map[int]bool{rootPID: true}
	queue := []node{{pid: rootPID, depth: 0}}
	res := treeWalk{
		rootStart: root.startTime,
		nodes:     make(map[procKey]uint64),
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		p, exists := snap.procs[cur.pid]
		if !exists {
			continue
		}
		res.rssBytes += p.rssBytes
		res.cpuPct += p.cpuPct
		res.procCount++
		res.nodes[procKey{pid: cur.pid, startTime: p.startTime}] = p.ticks
		if cur.depth >= maxTreeDepth {
			continue
		}
		for _, childPID := range snap.children[cur.pid] {
			if visited[childPID] {
				continue
			}
			visited[childPID] = true
			queue = append(queue, node{pid: childPID, depth: cur.depth + 1})
		}
	}
	if res.procCount == 0 {
		return treeWalk{}, false
	}
	return res, true
}

func parseDarwinPSOutput(out []byte) map[int]procInfo {
	procs := make(map[int]procInfo)
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		fields := strings.Fields(string(line))
		if len(fields) < 5 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		if strings.HasPrefix(fields[2], "Z") {
			continue
		}
		rssKB, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil {
			continue
		}
		cpu, err := strconv.ParseFloat(fields[4], 64)
		if err != nil {
			continue
		}
		procs[pid] = procInfo{
			ppid:     ppid,
			rssBytes: max(rssKB, 0) * 1024,
			cpuPct:   max(cpu, 0),
		}
	}
	return procs
}
