//go:build linux

package procres

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DanielTso/ccdeck/internal/core"
)

const (
	clkTck           = 100.0
	maxProcStatBytes = 4096
	minCPUWindow     = 250 * time.Millisecond
)

// New returns the OS process-tree resource sampler for Linux.
func New() Sampler {
	return &linuxSampler{
		procDir:      "/proc",
		pageSize:     int64(os.Getpagesize()),
		scanTTL:      scanTTL,
		minCPUWindow: minCPUWindow,
		prev:         map[int]cpuSample{},
		now:          time.Now,
		scan:         scanProcStats,
	}
}

type cpuSample struct {
	ticks      uint64
	at         time.Time
	lastCPUPct float64
}

type linuxSampler struct {
	mu           sync.Mutex
	procDir      string
	pageSize     int64
	scanTTL      time.Duration
	minCPUWindow time.Duration
	cache        procSnapshot
	prev         map[int]cpuSample
	now          func() time.Time
	scan         func(procDir string, pageSize int64) (map[int]procInfo, bool)
}

func (s *linuxSampler) Sample(rootPID int) *core.Resources {
	return s.sampleAt(s.procDir, rootPID, s.now())
}

func (s *linuxSampler) sampleAt(procDir string, rootPID int, now time.Time) *core.Resources {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rootPID <= 0 {
		return nil
	}
	if !s.cache.validAt(now, s.scanTTL) || s.cache.procDir != procDir {
		scanFn := s.scan
		if scanFn == nil {
			scanFn = scanProcStats
		}
		procs, ok := scanFn(procDir, s.pageSize)
		if !ok {
			return nil
		}
		s.cache = procSnapshot{
			procDir:  procDir,
			procs:    procs,
			children: buildChildren(procs),
			at:       now,
			valid:    true,
		}
		for pid := range s.prev {
			if _, alive := procs[pid]; !alive {
				delete(s.prev, pid)
			}
		}
	}

	totalRSS, totalTicks, _, procCount, ok := walkTree(s.cache, rootPID)
	if !ok {
		return nil
	}

	var cpuPct float64
	if prev, hasPrev := s.prev[rootPID]; hasPrev {
		elapsed := s.cache.at.Sub(prev.at)
		if elapsed < s.minCPUWindow {
			// Keep the previous baseline intact and reuse lastCPUPct so
			// back-to-back polls neither spike nor zero out CPU%.
			cpuPct = prev.lastCPUPct
		} else {
			if totalTicks > prev.ticks {
				deltaSec := float64(totalTicks-prev.ticks) / clkTck
				cpuPct = 100.0 * deltaSec / elapsed.Seconds()
			}
			s.prev[rootPID] = cpuSample{
				ticks:      totalTicks,
				at:         s.cache.at,
				lastCPUPct: cpuPct,
			}
		}
	} else {
		s.prev[rootPID] = cpuSample{
			ticks:      totalTicks,
			at:         s.cache.at,
			lastCPUPct: 0,
		}
	}

	return &core.Resources{
		CPUPercent: cpuPct,
		RSSBytes:   totalRSS,
		ProcCount:  procCount,
	}
}

func scanProcStats(procDir string, pageSize int64) (map[int]procInfo, bool) {
	ents, err := os.ReadDir(procDir)
	if err != nil {
		return nil, false
	}
	procs := make(map[int]procInfo, len(ents))
	for _, e := range ents {
		if e.Type()&fs.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		stat, err := readProcStatBounded(filepath.Join(procDir, e.Name(), "stat"))
		if err != nil {
			continue
		}
		if ps, ok := parseProcStat(pid, stat, pageSize); ok {
			procs[pid] = ps
		}
	}
	return procs, true
}

func readProcStatBounded(path string) ([]byte, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, fs.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fs.ErrInvalid
	}
	return io.ReadAll(io.LimitReader(f, maxProcStatBytes))
}

func parseProcStat(dirPID int, stat []byte, pageSize int64) (procInfo, bool) {
	openIdx := bytes.IndexByte(stat, '(')
	closeIdx := bytes.LastIndexByte(stat, ')')
	if openIdx <= 0 || closeIdx <= openIdx {
		return procInfo{}, false
	}
	statPID, err := strconv.Atoi(strings.TrimSpace(string(stat[:openIdx])))
	if err != nil || statPID != dirPID {
		return procInfo{}, false
	}
	fields := bytes.Fields(stat[closeIdx+1:]) // fields[0] is field 3 (state)
	const rssIdx = 24 - 3
	if len(fields) <= rssIdx || len(fields[0]) == 0 {
		return procInfo{}, false
	}
	switch fields[0][0] {
	case 'Z', 'X', 'x':
		return procInfo{}, false
	}
	ppid, err := strconv.Atoi(string(fields[4-3]))
	if err != nil {
		return procInfo{}, false
	}
	utime, err := strconv.ParseUint(string(fields[14-3]), 10, 64)
	if err != nil {
		return procInfo{}, false
	}
	stime, err := strconv.ParseUint(string(fields[15-3]), 10, 64)
	if err != nil {
		return procInfo{}, false
	}
	rssPages, err := strconv.ParseInt(string(fields[rssIdx]), 10, 64)
	if err != nil {
		return procInfo{}, false
	}
	return procInfo{
		ppid:     ppid,
		ticks:    utime + stime,
		rssBytes: max(rssPages, 0) * pageSize,
	}, true
}
