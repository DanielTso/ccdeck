//go:build darwin

package procres

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DanielTso/ccdeck/internal/core"
)

const psTimeout = time.Second

// New returns the OS process-tree resource sampler for macOS.
func New() Sampler {
	return &darwinSampler{
		scanTTL: scanTTL,
		now:     time.Now,
		runPS:   defaultRunPS,
	}
}

type darwinSampler struct {
	mu      sync.Mutex
	scanTTL time.Duration
	cache   procSnapshot
	now     func() time.Time
	runPS   func() ([]byte, error)
}

func defaultRunPS() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), psTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,rss=,%cpu=").Output()
}

func (s *darwinSampler) Sample(rootPID int) *core.Resources {
	return s.sampleAt(rootPID, s.now())
}

func (s *darwinSampler) sampleAt(rootPID int, now time.Time) *core.Resources {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rootPID <= 0 {
		return nil
	}
	if !s.cache.validAt(now, s.scanTTL) {
		runPS := s.runPS
		if runPS == nil {
			runPS = defaultRunPS
		}
		out, err := runPS()
		if err != nil {
			return nil
		}
		procs := parsePSOutput(out)
		s.cache = procSnapshot{
			procs:    procs,
			children: buildChildren(procs),
			at:       now,
			valid:    true,
		}
	}
	totalRSS, _, totalCPU, procCount, ok := walkTree(s.cache, rootPID)
	if !ok {
		return nil
	}
	return &core.Resources{
		CPUPercent: totalCPU,
		RSSBytes:   totalRSS,
		ProcCount:  procCount,
	}
}

func parsePSOutput(out []byte) map[int]procInfo {
	procs := make(map[int]procInfo)
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		fields := strings.Fields(string(line))
		if len(fields) < 4 {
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
		rssKB, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil {
			continue
		}
		cpu, err := strconv.ParseFloat(fields[3], 64)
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
