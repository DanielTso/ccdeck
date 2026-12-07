//go:build darwin

package procres

import (
	"math"
	"testing"
	"time"
)

func TestDarwinSamplerSkipsZombies(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := &darwinSampler{
		scanTTL: scanTTL,
		now:     func() time.Time { return now },
		runPS: func() ([]byte, error) {
			return []byte(
				"100 1 Ss 4096 10.0\n" +
					"101 100 Z+ 1024 80.0\n" +
					"102 100 R+ 2048 15.5\n",
			), nil
		},
	}

	res := s.Sample(100)
	if res == nil {
		t.Fatal("Sample(100) = nil")
	}
	wantRSS := int64(4096+2048) * 1024
	if res.ProcCount != 2 || res.RSSBytes != wantRSS || math.Abs(res.CPUPercent-25.5) > 1e-6 {
		t.Fatalf("res = %+v, want ProcCount=2 RSS=%d CPU=25.5", res, wantRSS)
	}
}
