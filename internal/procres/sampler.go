// Package procres samples OS process-tree CPU, memory, and process-count
// metrics for live sessions.
package procres

import (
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
	ppid     int
	rssBytes int64
	ticks    uint64
	cpuPct   float64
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

func walkTree(snap procSnapshot, rootPID int) (totalRSS int64, totalTicks uint64, totalCPU float64, procCount int, ok bool) {
	if _, exists := snap.procs[rootPID]; !exists {
		return 0, 0, 0, 0, false
	}
	type node struct {
		pid   int
		depth int
	}
	visited := map[int]bool{rootPID: true}
	queue := []node{{pid: rootPID, depth: 0}}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		p, exists := snap.procs[cur.pid]
		if !exists {
			continue
		}
		totalRSS += p.rssBytes
		totalTicks += p.ticks
		totalCPU += p.cpuPct
		procCount++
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
	if procCount == 0 {
		return 0, 0, 0, 0, false
	}
	return totalRSS, totalTicks, totalCPU, procCount, true
}
