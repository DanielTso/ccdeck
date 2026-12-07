//go:build unix

package index

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/DanielTso/ccdeck/internal/claude"
)

func TestFIFORejectionInIndexWithoutHanging(t *testing.T) {
	e := newEnv(t)
	seed(t, e)
	e.meter = filepath.Join(t.TempDir(), "meter")
	if err := os.MkdirAll(e.meter, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(e.cache, 0o700); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(e.cache, cacheFileName(e.dir))
	if err := syscall.Mkfifo(cachePath, 0o600); err != nil {
		t.Fatal(err)
	}
	transcriptFIFO := e.path(transcript("-home-user-fifo", "cccccccc-0000-4000-8000-000000000099"))
	if err := os.MkdirAll(filepath.Dir(transcriptFIFO), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(transcriptFIFO, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(e.path("sessions/888.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(e.meter, sessA+".json"), 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)

		if _, err := openFile(context.Background(), transcriptFIFO, nil, nil); err == nil {
			t.Error("openFile(FIFO): want error")
		}
		f := &file{path: transcriptFIFO}
		f.track(claude.NewAccumulator(), nil)
		f.tail = claude.NewTailer(transcriptFIFO, 0)
		f.resume(&cachedFile{State: claude.State{V: claude.StateVersion, Offset: 10}, FP: 1})
		if f.resumed {
			t.Error("resume(FIFO): resumed = true, want false")
		}
		if _, err := f.update(context.Background()); err == nil {
			t.Error("update(FIFO): want error")
		}

		s := e.open()
		if st := s.Stats(); st.Resumed != 0 || st.Sessions != 2 {
			t.Errorf("Stats with FIFOs = %+v, want Resumed=0 Sessions=2", st)
		}
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("index hung on FIFO")
	}
}
