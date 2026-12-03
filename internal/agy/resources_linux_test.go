//go:build linux

package agy

import (
	"os"
	"testing"
)

func TestNewResourceSampler(t *testing.T) {
	s := newResourceSampler()
	if s.Sample(0) != nil {
		t.Fatal("Sample(0) != nil")
	}
	res := s.Sample(os.Getpid())
	if res == nil || res.ProcCount < 1 || res.RSSBytes <= 0 {
		t.Fatalf("Sample(self) = %+v, want ProcCount>=1 and RSSBytes>0", res)
	}
}
