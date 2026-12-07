//go:build darwin

package procres

import (
	"context"
	"os/exec"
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
	return exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,state=,rss=,%cpu=").Output()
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
		procs := parseDarwinPSOutput(out)
		s.cache = procSnapshot{
			procs:    procs,
			children: buildChildren(procs),
			at:       now,
			valid:    true,
		}
	}
	tree, ok := walkTree(s.cache, rootPID)
	if !ok {
		return nil
	}
	return &core.Resources{
		CPUPercent: tree.cpuPct,
		RSSBytes:   tree.rssBytes,
		ProcCount:  tree.procCount,
	}
}
