package index

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/DanielTso/ccdeck/internal/claude"
	"github.com/DanielTso/ccdeck/internal/core"
)

func TestLoadCacheRejectsSymlinkAndOversized(t *testing.T) {
	e := newEnv(t)
	seed(t, e)
	if err := e.open().Close(); err != nil {
		t.Fatal(err)
	}
	cacheFiles, err := filepath.Glob(filepath.Join(e.cache, "index-*.json"))
	if err != nil || len(cacheFiles) != 1 {
		t.Fatalf("cache files = %v, %v", cacheFiles, err)
	}
	cachePath := cacheFiles[0]

	t.Run("symlink", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "real-cache.json")
		if err := os.Rename(cachePath, target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, cachePath); err != nil {
			t.Fatal(err)
		}
		s := e.open()
		if st := s.Stats(); st.Resumed != 0 {
			t.Errorf("Resumed = %d from symlinked cache, want 0", st.Resumed)
		}
		_ = s.Close()
	})

	t.Run("oversized", func(t *testing.T) {
		_ = os.Remove(cachePath)
		if err := os.WriteFile(cachePath, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(cachePath, maxCacheBytes+1); err != nil {
			t.Fatal(err)
		}
		s := e.open()
		if st := s.Stats(); st.Resumed != 0 {
			t.Errorf("Resumed = %d from oversized cache, want 0", st.Resumed)
		}
	})
}

func TestCorruptedCacheZeroOffsetAndFPRejected(t *testing.T) {
	for _, badOffset := range []int64{0, -10} {
		name := "zero_offset"
		if badOffset < 0 {
			name = "negative_offset"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.write(transcript("-home-user-widgets", sessA),
				userLine(t, t0, "Hello")+assistantLines(t, t0.Add(time.Second), "msg_a1", 100, 20, "Hi"))
			if err := e.open().Close(); err != nil {
				t.Fatal(err)
			}

			cacheFiles, err := filepath.Glob(filepath.Join(e.cache, "index-*.json"))
			if err != nil || len(cacheFiles) != 1 {
				t.Fatalf("cache files = %v, %v", cacheFiles, err)
			}
			data, err := os.ReadFile(cacheFiles[0])
			if err != nil {
				t.Fatal(err)
			}
			var cf cacheFile
			if err := json.Unmarshal(data, &cf); err != nil {
				t.Fatal(err)
			}
			p := e.path(transcript("-home-user-widgets", sessA))
			entry, ok := cf.Files[p]
			if !ok {
				t.Fatalf("missing cache entry for %s", p)
			}
			entry.State.Offset = badOffset
			entry.FP = 0
			cf.Files[p] = entry
			corrupted, err := json.Marshal(cf)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cacheFiles[0], corrupted, 0o600); err != nil {
				t.Fatal(err)
			}

			warm := e.open()
			if st := warm.Stats(); st.Resumed != 0 {
				t.Errorf("Resumed = %d, want 0 for corrupted cache", st.Resumed)
			}
			got := session(t, warm, sessA)
			if got.Messages != 1 || got.TotalUsage().Input != 100 || got.TotalUsage().Output != 20 {
				t.Errorf("corrupted cache caused wrong counts (double-count?): messages=%d usage=%+v",
					got.Messages, got.TotalUsage())
			}
		})
	}
}

func TestSessionRejectsSymlinkTranscript(t *testing.T) {
	dir := t.TempDir()
	realFile := filepath.Join(dir, "real.jsonl")
	body := userLine(t, t0, "Hello") + assistantLines(t, t0.Add(time.Second), "m1", 10, 2, "Hi")
	if err := os.WriteFile(realFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(dir, sessA+".jsonl")
	if err := os.Symlink(realFile, sym); err != nil {
		t.Fatal(err)
	}

	if _, err := openFile(context.Background(), sym, nil, nil); err == nil {
		t.Error("openFile(symlink): want error")
	}

	fi, err := os.Stat(realFile)
	if err != nil {
		t.Fatal(err)
	}
	r, err := os.Open(realFile)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := claude.Fingerprint(r, int64(len(body)))
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	acc := claude.NewAccumulator()
	acc.Line(0, []byte(body))
	f := &file{path: sym}
	f.resume(&cachedFile{Stamp: stampOf(fi), State: acc.State(), FP: fp})
	if f.resumed {
		t.Error("resume(symlink): resumed = true, want false")
	}
	f.track(claude.NewAccumulator(), nil)
	f.tail = claude.NewTailer(sym, 0)
	if _, err := f.update(context.Background()); err == nil {
		t.Error("update(symlink): want error")
	}

	e := newEnv(t)
	e.mkdir("projects/-home-user-sym")
	if err := os.Symlink(realFile, e.path(transcript("-home-user-sym", sessA))); err != nil {
		t.Fatal(err)
	}
	s := e.open()
	if _, ok := s.Session(sessA); ok {
		t.Error("Store published symlinked transcript")
	}
}

func TestSymlinkSessionsDirNotWatched(t *testing.T) {
	e := newEnv(t)
	outside := filepath.Join(t.TempDir(), "outside-sessions")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "701.json"), []byte(registryFile(t, 701, sessA, "busy", "", time.Now())), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(e.path("sessions")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, e.path("sessions")); err != nil {
		t.Fatal(err)
	}

	s := e.open()
	wl := s.w.WatchList()
	if slices.Contains(wl, e.path("sessions")) || slices.Contains(wl, outside) {
		t.Errorf("symlinked sessions dir was watched: %v", wl)
	}
	if _, ok := s.Session(sessA); ok {
		t.Error("live session read through symlinked sessions dir")
	}

	e2 := newEnv(t)
	if err := os.RemoveAll(e2.path("sessions")); err != nil {
		t.Fatal(err)
	}
	s2 := e2.open()
	if err := os.Symlink(outside, e2.path("sessions")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	wl2 := s2.w.WatchList()
	if slices.Contains(wl2, e2.path("sessions")) || slices.Contains(wl2, outside) {
		t.Errorf("dynamically symlinked sessions dir was watched: %v", wl2)
	}
	if _, ok := s2.Session(sessA); ok {
		t.Error("live session read through dynamically symlinked sessions dir")
	}
}

func TestDeletedOrRenamedProjectDirTriggersSweep(t *testing.T) {
	e := newEnv(t)
	seed(t, e)
	s := e.open()
	if _, ok := s.Session(sessA); !ok {
		t.Fatal("sessA missing after scan")
	}
	if _, ok := s.Session(sessB); !ok {
		t.Fatal("sessB missing after scan")
	}

	if err := os.Rename(e.path("projects/-home-user-widgets"), e.path("moved-widgets")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "sessA unpublished after project dir rename", func() bool {
		_, ok := s.Session(sessA)
		return !ok
	})
	if _, ok := s.Session(sessB); !ok {
		t.Fatal("sessB unexpectedly removed")
	}

	if err := os.Rename(e.path("projects"), e.path("moved-projects")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "sessB unpublished after projects dir rename", func() bool {
		_, ok := s.Session(sessB)
		return !ok
	})

	e.write(transcript("-home-user-recreated", sessA), userLine(t, t0, "Back"))
	waitFor(t, "sessA published after projects recreated", func() bool {
		_, ok := s.Session(sessA)
		return ok
	})
}

func TestRecreatedMeterDirRewatchedAndSymlinkIgnored(t *testing.T) {
	t.Run("recreated via fsnotify without poll", func(t *testing.T) {
		e := newEnv(t)
		e.meter = filepath.Join(t.TempDir(), "meter")
		ts := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
		e.write(transcript("-w", sessA), userLine(t, ts.Add(-time.Second), "hi")+assistantLines(t, ts, "m1", 1000, 10, "hello"))
		e.putReport(sessA, ts, 1.0)

		s := e.openWith(func(tn *tuning) {
			tn.poll = time.Hour
			tn.sweep = time.Hour
			tn.debounce = 50 * time.Millisecond
		})
		waitFor(t, "initial meter", func() bool {
			m := session(t, s, sessA).Meter
			return m != nil && m.CostUSD == 1.0
		})

		if err := os.RemoveAll(e.meter); err != nil {
			t.Fatal(err)
		}
		e.putReport(sessA, ts.Add(time.Second), 2.0)
		waitFor(t, "recreated meter dir read", func() bool {
			m := session(t, s, sessA).Meter
			return m != nil && m.CostUSD == 2.0
		})

		e.putReport(sessA, ts.Add(2*time.Second), 3.0)
		waitFor(t, "subsequent report via re-established watch", func() bool {
			m := session(t, s, sessA).Meter
			return m != nil && m.CostUSD == 3.0
		})
		if !slices.Contains(s.w.WatchList(), e.meter) {
			t.Errorf("meter dir %s missing from WatchList %v", e.meter, s.w.WatchList())
		}
	})

	t.Run("symlink meter dir ignored", func(t *testing.T) {
		e := newEnv(t)
		outside := filepath.Join(t.TempDir(), "outside-meter")
		e.meter = filepath.Join(t.TempDir(), "sym-meter")
		ts := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
		e.write(transcript("-w", sessA), userLine(t, ts.Add(-time.Second), "hi")+assistantLines(t, ts, "m1", 1000, 10, "hello"))

		origMeter := e.meter
		e.meter = outside
		e.putReport(sessA, ts, 9.0)
		e.meter = origMeter
		if err := os.Symlink(outside, e.meter); err != nil {
			t.Fatal(err)
		}

		s := e.open()
		if wl := s.w.WatchList(); slices.Contains(wl, e.meter) || slices.Contains(wl, outside) {
			t.Errorf("symlinked meter dir watched: %v", wl)
		}
		if got := session(t, s, sessA); got.Meter != nil || got.CostKind == core.CostClaude {
			t.Errorf("symlinked meter dir applied: meter=%+v costKind=%v", got.Meter, got.CostKind)
		}
	})

	t.Run("inode change detected without event", func(t *testing.T) {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			t.Fatal(err)
		}
		drained := make(chan struct{})
		go func() {
			defer close(drained)
			for {
				select {
				case _, ok := <-w.Events:
					if !ok {
						return
					}
				case _, ok := <-w.Errors:
					if !ok {
						return
					}
				}
			}
		}()
		defer func() {
			_ = w.Close()
			<-drained
		}()
		root := t.TempDir()
		meterDir := filepath.Join(root, "meter")
		if err := os.MkdirAll(meterDir, 0o700); err != nil {
			t.Fatal(err)
		}
		s := &Store{meterDir: meterDir, w: w, log: slog.New(slog.DiscardHandler)}
		s.watchMeters()
		first := s.meterInfo
		if first == nil || !slices.Contains(w.WatchList(), meterDir) {
			t.Fatalf("initial watch not set: info=%v list=%v", first, w.WatchList())
		}
		if err := os.Rename(meterDir, filepath.Join(root, "meter-old")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(meterDir, 0o700); err != nil {
			t.Fatal(err)
		}
		s.watchMeters()
		if s.meterInfo == nil || os.SameFile(first, s.meterInfo) {
			t.Errorf("meterInfo did not update on replaced dir: old=%v new=%v", first, s.meterInfo)
		}
		if !slices.Contains(w.WatchList(), meterDir) {
			t.Errorf("meterDir not re-watched after rename-replace: %v", w.WatchList())
		}

		if err := os.RemoveAll(meterDir); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "dead watch dropped", func() bool {
			return !slices.Contains(w.WatchList(), meterDir)
		})
		if err := os.MkdirAll(meterDir, 0o700); err != nil {
			t.Fatal(err)
		}
		s.watchMeters()
		if s.meterInfo == nil || !slices.Contains(w.WatchList(), meterDir) {
			t.Errorf("meterDir not re-watched after remove+recreate: info=%v list=%v", s.meterInfo, w.WatchList())
		}
	})
}
