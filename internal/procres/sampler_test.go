package procres

import (
	"math"
	"testing"
	"time"
)

func TestParseDarwinPSOutput(t *testing.T) {
	raw := []byte(
		"  0     0 R        100   1.0\n" +
			"bad line\n" +
			"100     1 Ss      4096  12.5\n" +
			"101   100 R+      2048  35.0\n" +
			"102   100 Z+         0  99.9\n" +
			"103   100 Z       1024  10.0\n" +
			"104   100 S        -50  -2.0\n" +
			"105   100 S     badrss   1.0\n" +
			"106   100 S       1024 badcpu\n",
	)

	procs := parseDarwinPSOutput(raw)
	if len(procs) != 3 {
		t.Fatalf("len(procs) = %d, want 3: %+v", len(procs), procs)
	}
	for _, skippedPID := range []int{0, 102, 103, 105, 106} {
		if _, ok := procs[skippedPID]; ok {
			t.Fatalf("PID %d should have been skipped: %+v", skippedPID, procs[skippedPID])
		}
	}

	snap := procSnapshot{
		procs:    procs,
		children: buildChildren(procs),
		at:       time.Now(),
		valid:    true,
	}
	tree, ok := walkTree(snap, 100)
	if !ok {
		t.Fatal("walkTree(100) = false, want true")
	}
	wantRSS := int64(4096+2048) * 1024
	if tree.procCount != 3 || tree.rssBytes != wantRSS || math.Abs(tree.cpuPct-47.5) > 1e-6 {
		t.Fatalf("tree = %+v, want procCount=3 rssBytes=%d cpuPct=47.5", tree, wantRSS)
	}
}
