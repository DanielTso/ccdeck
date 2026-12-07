//go:build linux

package procres

import (
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeFakeStat(t *testing.T, procDir string, pid, ppid int, comm string, state byte, utime, stime uint64, rssPages int64) {
	t.Helper()
	writeFakeStatWithStart(t, procDir, pid, ppid, comm, state, utime, stime, 100, rssPages)
}

func writeFakeStatWithStart(t *testing.T, procDir string, pid, ppid int, comm string, state byte, utime, stime, startTime uint64, rssPages int64) {
	t.Helper()
	dir := filepath.Join(procDir, fmt.Sprintf("%d", pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Fields: 1:pid 2:(comm) 3:state 4:ppid 5..13:0 14:utime 15:stime 16..21:0 22:starttime 23:0 24:rss
	stat := fmt.Sprintf("%d (%s) %c %d 1 1 0 -1 0 0 0 0 0 %d %d 0 0 20 0 1 0 %d 0 %d\n",
		pid, comm, state, ppid, utime, stime, startTime, rssPages)
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newTestLinuxSampler(procDir string, now func() time.Time) *linuxSampler {
	return &linuxSampler{
		procDir:      procDir,
		pageSize:     int64(os.Getpagesize()),
		scanTTL:      scanTTL,
		minCPUWindow: minCPUWindow,
		prev:         map[int]cpuSample{},
		now:          now,
		scan:         scanProcStats,
	}
}

func TestLinuxSamplerTreeCPUAndPruning(t *testing.T) {
	procDir := t.TempDir()
	pageSize := int64(os.Getpagesize())

	// Root 100 -> child 101 (odd comm with spaces/parens) -> grandchild 102.
	// Zombies/dead processes (103, 104) and symlinked stat (105) must be skipped.
	writeFakeStat(t, procDir, 100, 1, "claude", 'S', 100, 50, 500)
	writeFakeStat(t, procDir, 101, 100, "bash (sub)", 'R', 40, 10, 300)
	writeFakeStat(t, procDir, 102, 101, "go", 'S', 20, 5, 200)
	writeFakeStat(t, procDir, 103, 100, "defunct", 'Z', 999, 999, 999)
	writeFakeStat(t, procDir, 104, 100, "dead", 'X', 999, 999, 999)
	writeFakeStat(t, procDir, 200, 1, "other", 'S', 500, 500, 400)

	symDir := filepath.Join(procDir, "105")
	if err := os.MkdirAll(symDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(procDir, "200", "stat"), filepath.Join(symDir, "stat")); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := newTestLinuxSampler(procDir, func() time.Time { return now })

	if got := s.Sample(0); got != nil {
		t.Fatalf("Sample(0) = %+v, want nil", got)
	}
	if got := s.Sample(-5); got != nil {
		t.Fatalf("Sample(-5) = %+v, want nil", got)
	}

	r1 := s.Sample(100)
	if r1 == nil {
		t.Fatal("first sample = nil, want non-nil")
	}
	wantRSS := (500 + 300 + 200) * pageSize
	if r1.RSSBytes != wantRSS || r1.ProcCount != 3 || r1.CPUPercent != 0 {
		t.Fatalf("r1 = %+v, want RSS=%d ProcCount=3 CPU=0", r1, wantRSS)
	}

	// Second sample 2s later: +100 ticks across tree => 1.0s CPU in 2.0s => 50%.
	writeFakeStat(t, procDir, 100, 1, "claude", 'S', 130, 60, 510)
	writeFakeStat(t, procDir, 101, 100, "bash (sub)", 'R', 70, 20, 310)
	writeFakeStat(t, procDir, 102, 101, "go", 'S', 30, 15, 220)

	now = now.Add(2 * time.Second)
	r2 := s.Sample(100)
	if r2 == nil {
		t.Fatal("second sample = nil")
	}
	if math.Abs(r2.CPUPercent-50.0) > 1e-6 {
		t.Errorf("r2.CPUPercent = %v, want 50.0", r2.CPUPercent)
	}
	if r2.RSSBytes != (510+310+220)*pageSize {
		t.Errorf("r2.RSSBytes = %d, want %d", r2.RSSBytes, (510+310+220)*pageSize)
	}

	// Child exits causing total tree ticks to drop below prev; CPU must clamp to 0.
	if err := os.RemoveAll(filepath.Join(procDir, "101")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(procDir, "102")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	r3 := s.Sample(100)
	if r3 == nil || r3.CPUPercent != 0 || r3.ProcCount != 1 {
		t.Fatalf("after child exit: %+v, want CPU=0 ProcCount=1", r3)
	}

	// Remove PID 100 and sample PID 200; stale prev[100] must be pruned.
	if err := os.RemoveAll(filepath.Join(procDir, "100")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	if got := s.Sample(100); got != nil {
		t.Fatalf("dead root sample = %+v, want nil", got)
	}
	if got := s.Sample(200); got == nil || got.ProcCount != 1 {
		t.Fatalf("sample(200) = %+v, want ProcCount=1", got)
	}
	if _, exists := s.prev[100]; exists {
		t.Error("stale rootPID 100 was not pruned from prev")
	}
}

func TestLinuxSamplerScanCache(t *testing.T) {
	procDir := t.TempDir()
	pageSize := int64(os.Getpagesize())

	writeFakeStat(t, procDir, 100, 1, "claude", 'S', 100, 0, 100)
	writeFakeStat(t, procDir, 200, 1, "agy", 'S', 200, 0, 200)
	writeFakeStat(t, procDir, 300, 1, "claude", 'S', 300, 0, 300)

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	scanCalls := 0
	s := newTestLinuxSampler(procDir, func() time.Time { return now })
	s.scan = func(dir string, ps int64) (map[int]procInfo, bool) {
		scanCalls++
		return scanProcStats(dir, ps)
	}

	// Polling 3 live sessions within 500ms must scan /proc only once.
	if r := s.Sample(100); r == nil || r.RSSBytes != 100*pageSize {
		t.Fatalf("Sample(100) = %+v", r)
	}
	now = now.Add(100 * time.Millisecond)
	if r := s.Sample(200); r == nil || r.RSSBytes != 200*pageSize {
		t.Fatalf("Sample(200) = %+v", r)
	}
	now = now.Add(399 * time.Millisecond) // 499ms since t0
	if r := s.Sample(300); r == nil || r.RSSBytes != 300*pageSize {
		t.Fatalf("Sample(300) = %+v", r)
	}
	if scanCalls != 1 {
		t.Fatalf("scanCalls within TTL = %d, want 1", scanCalls)
	}

	// Advancing past 500ms triggers one fresh scan, reused across the next batch.
	writeFakeStat(t, procDir, 100, 1, "claude", 'S', 125, 0, 110)
	writeFakeStat(t, procDir, 200, 1, "agy", 'S', 250, 0, 210)
	now = now.Add(1 * time.Millisecond) // exactly 500ms since t0
	r100 := s.Sample(100)
	r200 := s.Sample(200)
	if scanCalls != 2 {
		t.Fatalf("scanCalls after TTL = %d, want 2", scanCalls)
	}
	if r100 == nil || math.Abs(r100.CPUPercent-50.0) > 1e-6 {
		t.Fatalf("r100 = %+v, want CPU=50", r100)
	}
	if r200 == nil || math.Abs(r200.CPUPercent-100.0) > 1e-6 {
		t.Fatalf("r200 = %+v, want CPU=100", r200)
	}
}

func TestLinuxSamplerMinCPUWindow(t *testing.T) {
	procDir := t.TempDir()
	writeFakeStat(t, procDir, 100, 1, "claude", 'S', 100, 0, 100)

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := newTestLinuxSampler(procDir, func() time.Time { return now })
	// Disable scanTTL so sub-250ms calls perform fresh reads and exercise the
	// minCPUWindow guard directly.
	s.scanTTL = 0

	r1 := s.Sample(100)
	if r1 == nil || r1.CPUPercent != 0 {
		t.Fatalf("r1 = %+v, want CPU=0", r1)
	}

	// +1s, +50 ticks => 50% CPU.
	writeFakeStat(t, procDir, 100, 1, "claude", 'S', 150, 0, 100)
	now = now.Add(time.Second)
	r2 := s.Sample(100)
	if r2 == nil || math.Abs(r2.CPUPercent-50.0) > 1e-6 {
		t.Fatalf("r2 = %+v, want CPU=50", r2)
	}
	baselineAt := s.prev[100].at
	baselineNodes := maps.Clone(s.prev[100].nodes)

	// Back-to-back sample 50ms later (< 250ms) with +20 ticks: must keep the
	// previous baseline intact and reuse lastCPUPct (50%), not spike to 400%.
	writeFakeStat(t, procDir, 100, 1, "claude", 'S', 170, 0, 120)
	now = now.Add(50 * time.Millisecond)
	r3 := s.Sample(100)
	if r3 == nil || math.Abs(r3.CPUPercent-50.0) > 1e-6 {
		t.Fatalf("r3 = %+v, want reused CPU=50", r3)
	}
	if !s.prev[100].at.Equal(baselineAt) || !maps.Equal(s.prev[100].nodes, baselineNodes) {
		t.Fatalf("baseline mutated inside minCPUWindow: got (%v, %v), want (%v, %v)",
			s.prev[100].at, s.prev[100].nodes, baselineAt, baselineNodes)
	}

	// Advance to 250ms past baselineAt (+20 ticks more => +40 ticks in 0.25s => 160%).
	writeFakeStat(t, procDir, 100, 1, "claude", 'S', 190, 0, 130)
	now = baselineAt.Add(minCPUWindow)
	r4 := s.Sample(100)
	if r4 == nil || math.Abs(r4.CPUPercent-160.0) > 1e-6 {
		t.Fatalf("r4 = %+v, want CPU=160", r4)
	}
}

func TestLinuxSamplerCycleAndDepthGuard(t *testing.T) {
	procDir := t.TempDir()
	pageSize := int64(os.Getpagesize())

	// Mutual cycle: 10 -> 11 -> 10.
	writeFakeStat(t, procDir, 10, 11, "a", 'S', 10, 0, 10)
	writeFakeStat(t, procDir, 11, 10, "b", 'S', 10, 0, 20)

	now := time.Now()
	s := newTestLinuxSampler(procDir, func() time.Time { return now })
	r := s.Sample(10)
	if r == nil || r.ProcCount != 2 || r.RSSBytes != 30*pageSize {
		t.Fatalf("cycle sample = %+v, want ProcCount=2 RSS=%d", r, 30*pageSize)
	}

	// Chain deeper than maxTreeDepth (depth 0..16 = 17 nodes, depth 17 ignored).
	chainDir := t.TempDir()
	for i := 0; i <= maxTreeDepth+3; i++ {
		pid := 1000 + i
		ppid := 1
		if i > 0 {
			ppid = 1000 + i - 1
		}
		writeFakeStat(t, chainDir, pid, ppid, "node", 'S', 1, 0, 1)
	}
	s2 := newTestLinuxSampler(chainDir, func() time.Time { return now })
	r2 := s2.Sample(1000)
	if r2 == nil || r2.ProcCount != maxTreeDepth+1 {
		t.Fatalf("deep chain ProcCount = %v, want %d", r2, maxTreeDepth+1)
	}
}

func TestLinuxSamplerChildExitPreservesSurvivingCPU(t *testing.T) {
	procDir := t.TempDir()

	writeFakeStatWithStart(t, procDir, 100, 1, "claude", 'S', 100, 0, 100, 200)
	writeFakeStatWithStart(t, procDir, 101, 100, "busy-child", 'R', 500, 0, 105, 100)
	writeFakeStatWithStart(t, procDir, 102, 100, "worker", 'R', 200, 0, 106, 100)

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := newTestLinuxSampler(procDir, func() time.Time { return now })

	r1 := s.Sample(100)
	if r1 == nil || r1.ProcCount != 3 || r1.CPUPercent != 0 {
		t.Fatalf("r1 = %+v, want ProcCount=3 CPU=0", r1)
	}

	if err := os.RemoveAll(filepath.Join(procDir, "101")); err != nil {
		t.Fatal(err)
	}
	writeFakeStatWithStart(t, procDir, 100, 1, "claude", 'S', 160, 0, 100, 200)
	writeFakeStatWithStart(t, procDir, 102, 100, "worker", 'R', 240, 0, 106, 100)

	now = now.Add(2 * time.Second)
	r2 := s.Sample(100)
	if r2 == nil || r2.ProcCount != 2 {
		t.Fatalf("r2 = %+v, want ProcCount=2", r2)
	}
	if math.Abs(r2.CPUPercent-50.0) > 1e-6 {
		t.Fatalf("r2.CPUPercent = %v, want 50.0", r2.CPUPercent)
	}

	writeFakeStatWithStart(t, procDir, 103, 100, "new-child", 'R', 50, 0, 110, 50)
	writeFakeStatWithStart(t, procDir, 104, 100, "older-proc", 'S', 9000, 0, 50, 50)

	now = now.Add(2 * time.Second)
	r3 := s.Sample(100)
	if r3 == nil || r3.ProcCount != 4 {
		t.Fatalf("r3 = %+v, want ProcCount=4", r3)
	}
	if math.Abs(r3.CPUPercent-25.0) > 1e-6 {
		t.Fatalf("r3.CPUPercent = %v, want 25.0", r3.CPUPercent)
	}

	writeFakeStatWithStart(t, procDir, 103, 100, "reused-child", 'R', 30, 0, 200, 50)
	now = now.Add(2 * time.Second)
	r4 := s.Sample(100)
	if r4 == nil || math.Abs(r4.CPUPercent-15.0) > 1e-6 {
		t.Fatalf("r4 = %+v, want CPU=15.0", r4)
	}
}

func TestLinuxSamplerPIDReuseResetsBaseline(t *testing.T) {
	procDir := t.TempDir()

	writeFakeStatWithStart(t, procDir, 100, 1, "agy", 'S', 100, 0, 100, 200)

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := newTestLinuxSampler(procDir, func() time.Time { return now })
	s.scanTTL = 0

	if r1 := s.Sample(100); r1 == nil || r1.CPUPercent != 0 {
		t.Fatalf("r1 = %+v, want CPU=0", r1)
	}

	writeFakeStatWithStart(t, procDir, 100, 1, "agy", 'S', 200, 0, 100, 200)
	now = now.Add(2 * time.Second)
	r2 := s.Sample(100)
	if r2 == nil || math.Abs(r2.CPUPercent-50.0) > 1e-6 {
		t.Fatalf("r2 = %+v, want CPU=50.0", r2)
	}

	writeFakeStatWithStart(t, procDir, 100, 1, "other", 'S', 10, 0, 2000, 100)
	now = now.Add(50 * time.Millisecond)
	r3 := s.Sample(100)
	if r3 == nil || r3.CPUPercent != 0 {
		t.Fatalf("r3 after quick PID reuse = %+v, want CPU=0", r3)
	}
	if s.prev[100].rootStart != 2000 {
		t.Fatalf("prev[100].rootStart = %d, want 2000", s.prev[100].rootStart)
	}

	writeFakeStatWithStart(t, procDir, 100, 1, "third", 'S', 9999, 0, 3000, 100)
	now = now.Add(2 * time.Second)
	r4 := s.Sample(100)
	if r4 == nil || r4.CPUPercent != 0 {
		t.Fatalf("r4 after PID reuse = %+v, want CPU=0", r4)
	}
	if s.prev[100].rootStart != 3000 {
		t.Fatalf("prev[100].rootStart = %d, want 3000", s.prev[100].rootStart)
	}

	writeFakeStatWithStart(t, procDir, 100, 1, "third", 'S', 10099, 0, 3000, 100)
	now = now.Add(2 * time.Second)
	r5 := s.Sample(100)
	if r5 == nil || math.Abs(r5.CPUPercent-50.0) > 1e-6 {
		t.Fatalf("r5 = %+v, want CPU=50.0", r5)
	}
}
