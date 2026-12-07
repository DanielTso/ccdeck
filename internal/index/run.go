package index

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/DanielTso/ccdeck/internal/claude"
	"github.com/DanielTso/ccdeck/internal/core"
)

// run owns the parse state: it does the start-up scan, then applies file
// events, polls and sweeps until the store is closed.
func (s *Store) run() {
	defer s.wg.Done()
	s.loadPrices()
	s.loadCatalog()
	s.addWatches()
	s.scan()
	close(s.ready)
	if s.closed() {
		return
	}
	s.scanned = true
	s.save()
	s.prevCache = nil

	poll := time.NewTicker(s.tn.poll)
	defer poll.Stop()
	lastSweep := time.Now()
	for {
		select {
		case <-s.done:
			return
		case <-s.kick:
			s.process()
		case now := <-poll.C:
			if now.Sub(lastSweep) >= s.tn.sweep {
				s.sweep()
				lastSweep = now
			} else {
				s.pollLive()
			}
		}
	}
}

// scan reads every transcript in a bounded worker pool and publishes each
// session as it completes, live sessions and then the most recently
// modified first.
func (s *Store) scan() {
	s.regs = s.readRegistry()
	s.refreshMeters()
	cache := s.loadCache()
	s.prevCache = cache // kept by a save before the scan completes
	files, err := s.paths.Transcripts()
	if err != nil {
		s.log.Warn("index: list transcripts", "err", err)
	}
	s.order(files)

	var stats Stats
	allResumed := true
	for t := range s.loadAll(files, cache) {
		if t.main == nil {
			continue // vanished since it was listed
		}
		s.tracked[t.id] = t
		s.publish(t, false, false)
		for _, f := range t.files() {
			st := f.acc.State()
			stats.Files++
			stats.Lines += st.Lines
			stats.Skipped += st.Skipped
			if f.resumed {
				stats.Resumed++
			} else {
				allResumed = false
			}
			if cf, ok := cache[f.path]; !ok || cf.State.Offset != st.Offset || cf.Stamp != f.stamp {
				allResumed = false
			}
		}
	}
	for id := range s.regs {
		if _, ok := s.tracked[id]; !ok {
			s.reconcile(id, "", false)
		}
	}
	s.publishLimits()
	if !allResumed || len(cache) != stats.Files {
		s.dirty = true
	}

	s.mu.Lock()
	stats.Sessions = len(s.sums)
	stats.ScanTime = time.Since(s.start)
	s.stats = stats
	s.mu.Unlock()
}

// order sorts files so that live sessions come first, then the most
// recently modified.
func (s *Store) order(files []claude.TranscriptFile) {
	mtime := make(map[string]time.Time, len(files))
	for _, f := range files {
		if fi, err := os.Lstat(f.Path); err == nil && fi.Mode().IsRegular() {
			mtime[f.Path] = fi.ModTime()
		}
	}
	slices.SortStableFunc(files, func(a, b claude.TranscriptFile) int {
		_, liveA := s.regs[a.SessionID]
		_, liveB := s.regs[b.SessionID]
		if liveA != liveB {
			if liveA {
				return -1
			}
			return 1
		}
		return mtime[b.Path].Compare(mtime[a.Path])
	})
}

// loadAll loads files on tn.workers goroutines and delivers the results in
// completion order. The channel is closed when every file is done, or soon
// after the store is closed.
func (s *Store) loadAll(files []claude.TranscriptFile, cache map[string]cachedFile) <-chan *tracked {
	jobs := make(chan claude.TranscriptFile)
	results := make(chan *tracked)
	go func() {
		defer close(jobs)
		for _, f := range files {
			select {
			case jobs <- f:
			case <-s.done:
				return
			}
		}
	}()
	var wg sync.WaitGroup
	for range max(s.tn.workers, 1) {
		wg.Go(func() {
			for f := range jobs {
				// After Close, load stops between lines and returns what it
				// read, which is still delivered so that it can be cached.
				results <- load(s.ctx, f.SessionID, f.Path, cache, s.thresholds, s.log)
			}
		})
	}
	go func() {
		wg.Wait()
		close(results)
	}()
	return results
}

// pending is work collected from file events for run.
type pending struct {
	sessions   map[string]string // session id → main transcript path
	registry   bool              // the registry directory changed
	meter      bool              // the meter directory changed
	meterReset bool
	sweep      bool // something was missed: rescan everything
}

// mark records work for run under pmu.
func (s *Store) mark(f func(p *pending)) {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	if s.pend.sessions == nil {
		s.pend.sessions = map[string]string{}
	}
	f(&s.pend)
}

// process applies the pending work.
func (s *Store) process() {
	s.pmu.Lock()
	p := s.pend
	s.pend = pending{}
	s.pmu.Unlock()

	if p.meterReset {
		if s.w != nil && s.meterInfo != nil {
			_ = s.w.Remove(s.meterDir)
		}
		s.meterInfo = nil
	}
	if p.sweep {
		s.sweep()
		return
	}
	if p.registry {
		s.refreshLive()
	}
	if p.meter {
		s.refreshMeters()
	}
	for id, path := range p.sessions {
		s.refresh(id, path)
	}
}

// pollLive is the safety net that runs every poll interval: it notices
// dead processes and extends the transcripts of live sessions.
func (s *Store) pollLive() {
	reconciled := s.refreshLive()
	s.refreshMeters()
	for id := range s.regs {
		if reconciled[id] {
			continue
		}
		if t, ok := s.tracked[id]; ok {
			s.refresh(id, t.path)
		}
	}
}

// sweep rescans everything: prices, catalog, registry, and every
// transcript. It finds sessions whose events were missed, drops vanished
// ones, and rebuilds every summary, so recent samples age out. Then it
// saves the cache if anything changed. When the long-prompt thresholds
// changed, every transcript is read again from the start, because usage is
// filed by tier as it is read.
func (s *Store) sweep() {
	_ = s.loadPrices()
	s.loadCatalog()
	s.refreshLive()
	s.refreshMeters()
	s.cleanMeters(time.Now())
	files, err := s.paths.Transcripts()
	if err != nil {
		s.log.Warn("index: list transcripts", "err", err)
		return
	}
	listed := make(map[string]bool, len(files))
	for _, f := range files {
		listed[f.SessionID] = true
		s.refresh(f.SessionID, f.Path)
	}
	for id, t := range s.tracked {
		if !listed[id] {
			s.refresh(id, t.path)
		}
	}
	if s.dirty {
		s.save()
	}
}

// refresh brings one session up to date and republishes it. path is its
// main transcript, or empty when not known.
func (s *Store) refresh(id, path string) {
	s.reconcile(id, path, true)
}

func (s *Store) reconcile(id, path string, syncLimits bool) {
	t, ok := s.tracked[id]
	if !ok {
		if path == "" && !s.live(id) {
			return
		}
		if path != "" {
			t = load(s.ctx, id, path, nil, s.thresholds, s.log)
		} else {
			t = &tracked{id: id, subs: map[string]*subagent{}}
		}
		if t.main == nil && !s.live(id) {
			return
		}
		s.tracked[id] = t
		if t.main != nil {
			s.dirty = true
		}
		s.publish(t, t.main != nil, syncLimits)
		return
	}
	if t.path == "" && path != "" {
		t.path = path
	}

	grew := false
	if t.main == nil && t.path != "" {
		if f, err := openFile(s.ctx, t.path, nil, s.thresholds); err == nil {
			t.main, grew = f, true
		}
	} else if t.main != nil {
		nf, c, err := syncFile(s.ctx, t.main, s.thresholds)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			t.main, t.subs = nil, map[string]*subagent{}
		case s.ctx.Err() != nil:
		case err != nil:
			s.log.Warn("index: read transcript", "path", t.path, "err", err)
		default:
			t.main = nf
		}
		grew = c
	}
	subsChanged := t.main != nil && syncSubagents(s.ctx, t, nil, s.thresholds, s.log)
	if grew || subsChanged {
		s.dirty = true
	}

	if t.main == nil && !s.live(id) {
		delete(s.tracked, id)
		s.unpublish(id)
		return
	}
	s.publish(t, grew, syncLimits)
}

// live reports whether a live process owns session id.
func (s *Store) live(id string) bool {
	_, ok := s.regs[id]
	return ok
}

func (s *Store) readRegistry() map[string]claude.Registration {
	regs, err := claude.ReadRegistry(s.paths.SessionsDir(), s.tn.procs)
	if err != nil {
		s.log.Warn("index: read registry", "err", err)
	}
	m := make(map[string]claude.Registration, len(regs))
	for _, r := range regs {
		m[r.SessionID] = r
	}
	return m
}

// beingRewritten reports whether a registration that just failed to read
// is more likely caught mid-write than gone: its file is still there, its
// process is still alive, and no other entry claims the process. Its last
// good reading is then kept until the file reads cleanly again.
func (s *Store) beingRewritten(r claude.Registration) bool {
	for _, now := range s.regs {
		if now.Live.PID == r.Live.PID {
			return false // the process moved on to another session
		}
	}
	name := s.paths.SessionRegistrationFile(r.Live.PID)
	if fi, err := os.Lstat(name); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	return s.tn.procs.Alive(r.Live.PID, r.ProcStart)
}

// refreshLive rereads the registry and republishes the sessions whose live
// state changed. A live session with no transcript is listed; it is
// dropped again when its process goes away.
func (s *Store) refreshLive() map[string]bool {
	old := s.regs
	s.regs = s.readRegistry()
	for id, was := range old {
		if _, ok := s.regs[id]; !ok && s.beingRewritten(was) {
			s.regs[id] = was
		}
	}
	ids := slices.Collect(maps.Keys(old))
	for id := range s.regs {
		if _, ok := old[id]; !ok {
			ids = append(ids, id)
		}
	}
	var reconciled map[string]bool
	for _, id := range ids {
		was, wasLive := old[id]
		now, isLive := s.regs[id]
		if wasLive == isLive && reflect.DeepEqual(was, now) {
			continue
		}
		if reconciled == nil {
			reconciled = make(map[string]bool, len(ids))
		}
		reconciled[id] = true
		s.reconcile(id, "", true)
	}
	return reconciled
}

// publish rebuilds t's summary and, when it differs from the published
// one, publishes it and notifies subscribers. entries says the main
// transcript grew, which subscribers hear about as EntriesChanged.
func (s *Store) publish(t *tracked, entries, syncLimits bool) {
	sum := s.summarize(t, time.Now())
	var subPaths map[string]string
	if len(t.subs) > 0 {
		subPaths = make(map[string]string, len(t.subs))
		for p, sa := range t.subs {
			subPaths[sa.id] = p
		}
	}
	s.mu.Lock()
	old, ok := s.sums[t.id]
	changed := !ok || !reflect.DeepEqual(old.sum, sum)
	if changed || !maps.Equal(old.subPaths, subPaths) {
		s.sums[t.id] = published{sum: sum, days: t.dayBuckets(), subPaths: subPaths}
		if changed {
			s.sorted = nil
		}
	}
	s.mu.Unlock()
	if changed {
		s.subs.notify(core.Event{Kind: core.SessionsChanged, SessionID: t.id})
	}
	if syncLimits {
		if _, has := s.meters[t.id]; !ok && has {
			s.publishLimits() // a report of this store's sessions now
		}
	}
	if entries {
		s.subs.notify(core.Event{Kind: core.EntriesChanged, SessionID: t.id})
	}
}

func (s *Store) unpublish(id string) {
	s.mu.Lock()
	_, ok := s.sums[id]
	delete(s.sums, id)
	s.sorted = nil
	s.mu.Unlock()
	if ok {
		s.subs.notify(core.Event{Kind: core.SessionsChanged, SessionID: id})
	}
	if _, has := s.meters[id]; ok && has {
		s.publishLimits() // no longer a report of this store's sessions
	}
}

// loadPrices rereads Claude Code's price cache when its file changed and
// lays the configured overrides over it. It reports whether the long-prompt
// thresholds changed; a file that cannot be read keeps the old ones.
func (s *Store) loadPrices() (thresholdsChanged bool) {
	var st fileStamp
	if fi, err := os.Lstat(s.paths.ConfigFile); err == nil && fi.Mode().IsRegular() {
		st = stampOf(fi)
	}
	if s.prices != nil && st == s.priceStamp {
		return false
	}
	p, th, err := claude.ReadPrices(s.paths.ConfigFile)
	switch {
	case err == nil, errors.Is(err, fs.ErrNotExist):
		if th == nil {
			th = claude.Thresholds{}
		}
		thresholdsChanged = s.thresholds != nil && !maps.Equal(th, s.thresholds)
		s.thresholds = th
	default:
		s.log.Warn("index: read prices", "err", err)
		if s.thresholds == nil {
			s.thresholds = claude.Thresholds{}
		}
		if s.prices != nil {
			return false
		}
	}
	merged := claude.Prices{}
	maps.Copy(merged, p)
	maps.Copy(merged, s.overrides)
	s.mu.Lock()
	s.prices = merged
	s.mu.Unlock()
	s.priceStamp = st
	return thresholdsChanged
}

func (s *Store) loadCatalog() {
	c, err := claude.ReadCatalog(s.paths.CatalogDir())
	if err != nil {
		s.log.Warn("index: read model catalog", "err", err)
		return
	}
	s.catalog = c
}
