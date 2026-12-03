package agy

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/DanielTso/ccdeck/internal/core"
)

// ErrAgyDir is returned by New, wrapped with the directory and reason, when
// the Antigravity CLI directory is missing or cannot be read.
var ErrAgyDir = errors.New("agy: cannot read the Antigravity CLI directory")

// ErrUnknownSession is returned by Entries when the session ID is not known to
// the store.
var ErrUnknownSession = errors.New("agy: unknown session")

// Price is what a model costs, in dollars per million tokens.
type Price struct {
	Input        float64
	Output       float64
	CacheRead    float64
	CacheWrite5m float64
	CacheWrite1h float64
}

// Options configures an agy Store. Every field is optional.
type Options struct {
	// AgyDir is the Antigravity CLI state directory. Empty means
	// $ANTIGRAVITY_CLI_DIR, else ~/.gemini/antigravity-cli.
	AgyDir string
	// Prices maps model IDs to per-million-token rates used to estimate CostUSD.
	Prices map[string]Price
	// Logger receives warnings about unreadable files or watcher errors.
	Logger *slog.Logger
}

// Stats describes the start-up scan and watcher state, for diagnostics.
type Stats struct {
	Sessions int
	Files    int
	Lines    int
	Skipped  int
	Watches  int
	ScanTime time.Duration
	Watching bool
}

const (
	defaultDebounce      = 50 * time.Millisecond
	defaultPollInterval  = 2 * time.Second
	defaultLiveWindow    = 5 * time.Minute
	defaultBusyWindow    = 15 * time.Second
	defaultRunningWindow = 30 * time.Minute
)

type tuning struct {
	debounce      time.Duration
	poll          time.Duration
	liveWindow    time.Duration
	busyWindow    time.Duration
	runningWindow time.Duration
	noWatch       bool
	procs         processFinder
	resources     resourceSampler
	now           func() time.Time
}

func defaultTuning() tuning {
	return tuning{
		debounce:      defaultDebounce,
		poll:          defaultPollInterval,
		liveWindow:    defaultLiveWindow,
		busyWindow:    defaultBusyWindow,
		runningWindow: defaultRunningWindow,
		procs:         systemProcessFinder{},
		resources:     newResourceSampler(),
		now:           time.Now,
	}
}

type published struct {
	sum  core.Session
	days dayBuckets
}

type cachedEntry struct {
	parsed parsedTranscript
}

// Store is a read-only live core.Store over an Antigravity CLI directory.
// Create it with New and release it with Close.
type Store struct {
	paths  Paths
	prices map[string]Price
	log    *slog.Logger
	tn     tuning
	start  time.Time
	w      *fsnotify.Watcher

	procs         processFinder
	resources     resourceSampler
	now           func() time.Time
	liveWindow    time.Duration
	busyWindow    time.Duration
	runningWindow time.Duration
	pollInterval  time.Duration

	// Owned by the run goroutine.
	cache map[string]cachedEntry

	mu       sync.Mutex
	sums     map[string]published
	subPaths map[string]string
	sorted   []core.Session
	prompts  []core.PromptHit // newest first
	stats    Stats

	kick      chan struct{}
	subs      subscribers
	ready     chan struct{}
	readyOnce sync.Once
	done      chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

var _ core.Store = (*Store)(nil)

// New creates and starts a Store over an Antigravity CLI directory. It returns
// once the directory is validated; the initial scan runs in the background and
// closes Ready when complete.
func New(opts Options) (*Store, error) {
	return newStore(opts, defaultTuning())
}

func newStore(opts Options, tn tuning) (*Store, error) {
	paths, err := ResolvePaths(opts.AgyDir)
	if err != nil {
		return nil, err
	}
	if paths.Dir, err = filepath.Abs(paths.Dir); err != nil {
		return nil, err
	}
	if err := checkAgyDir(paths); err != nil {
		return nil, err
	}

	if tn.debounce <= 0 {
		tn.debounce = defaultDebounce
	}
	if tn.poll <= 0 {
		tn.poll = defaultPollInterval
	}
	if tn.liveWindow <= 0 {
		tn.liveWindow = defaultLiveWindow
	}
	if tn.busyWindow <= 0 {
		tn.busyWindow = defaultBusyWindow
	}
	if tn.runningWindow <= 0 {
		tn.runningWindow = defaultRunningWindow
	}
	if tn.procs == nil {
		tn.procs = systemProcessFinder{}
	}
	if tn.resources == nil {
		tn.resources = newResourceSampler()
	}
	if tn.now == nil {
		tn.now = time.Now
	}

	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	var w *fsnotify.Watcher
	if !tn.noWatch {
		w, err = fsnotify.NewWatcher()
		if err != nil {
			log.Warn("agy: watching unavailable, polling only", "err", err)
			w = nil
		}
	}

	s := &Store{
		paths:         paths,
		prices:        maps.Clone(opts.Prices),
		log:           log,
		tn:            tn,
		start:         time.Now(),
		w:             w,
		procs:         tn.procs,
		resources:     tn.resources,
		now:           tn.now,
		liveWindow:    tn.liveWindow,
		busyWindow:    tn.busyWindow,
		runningWindow: tn.runningWindow,
		pollInterval:  tn.poll,
		cache:         map[string]cachedEntry{},
		sums:          map[string]published{},
		subPaths:      map[string]string{},
		kick:          make(chan struct{}, 1),
		ready:         make(chan struct{}),
		done:          make(chan struct{}),
	}

	s.wg.Add(1)
	go s.run()
	if s.w != nil {
		s.wg.Add(1)
		go s.watch()
	}
	return s, nil
}

func checkAgyDir(p Paths) error {
	fi, err := os.Stat(p.Dir)
	switch {
	case err != nil:
		return fmt.Errorf("%w %s: %w", ErrAgyDir, p.Dir, err)
	case !fi.IsDir():
		return fmt.Errorf("%w %s: not a directory", ErrAgyDir, p.Dir)
	}
	if _, err := os.ReadDir(p.Dir); err != nil {
		return fmt.Errorf("%w %s: %w", ErrAgyDir, p.Dir, err)
	}
	if _, err := os.ReadDir(p.BrainDir()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w %s: %w", ErrAgyDir, p.Dir, err)
	}
	return nil
}

// Ready returns a channel that is closed once the initial scan has finished,
// or when Close is called first.
func (s *Store) Ready() <-chan struct{} {
	return s.ready
}

// Stats returns scan and watcher statistics.
func (s *Store) Stats() Stats {
	s.mu.Lock()
	st := s.stats
	s.mu.Unlock()
	if s.w != nil {
		st.Watching = true
		if !s.closed() {
			st.Watches = len(s.w.WatchList())
		}
	}
	return st
}

// Sessions returns a snapshot of all top-level sessions sorted by LastActivity
// descending (tie-broken by ID ascending), with mutable maps and slices
// deep-copied.
func (s *Store) Sessions() []core.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sorted == nil {
		s.sorted = make([]core.Session, 0, len(s.sums))
		for _, p := range s.sums {
			s.sorted = append(s.sorted, p.sum)
		}
		slices.SortFunc(s.sorted, func(a, b core.Session) int {
			if c := b.LastActivity.Compare(a.LastActivity); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
	}
	out := make([]core.Session, len(s.sorted))
	for i, sess := range s.sorted {
		out[i] = cloneSession(sess)
	}
	return out
}

// Session returns a snapshot of one top-level session by ID.
func (s *Store) Session(id string) (core.Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.sums[id]
	if !ok {
		return core.Session{}, false
	}
	return cloneSession(p.sum), true
}

func cloneSession(s core.Session) core.Session {
	s.Usage = maps.Clone(s.Usage)
	s.Recent = slices.Clone(s.Recent)
	s.Subagents = slices.Clone(s.Subagents)
	if s.Live != nil {
		cp := *s.Live
		if cp.Resources != nil {
			res := *cp.Resources
			cp.Resources = &res
		}
		s.Live = &cp
	}
	if s.Meter != nil {
		cp := *s.Meter
		s.Meter = &cp
	}
	return s
}

func validConversationID(id string) bool {
	return id != "" && id != "." && !strings.ContainsAny(id, "/\\") && !strings.Contains(id, "..")
}

// Entries returns up to limit most recent conversation entries of a session's
// main thread (or a subagent conversation's transcript), oldest first.
// limit <= 0 returns all entries.
func (s *Store) Entries(id string, limit int) ([]core.Entry, error) {
	if !validConversationID(id) {
		return nil, fmt.Errorf("%w: %s", ErrUnknownSession, id)
	}
	s.mu.Lock()
	p, ok := s.sums[id]
	subPath := s.subPaths[id]
	s.mu.Unlock()
	if ok {
		if p.sum.Path == "" {
			return nil, nil
		}
		return parseEntries(p.sum.Path, limit)
	}
	if subPath != "" {
		return parseEntries(subPath, limit)
	}
	convDir := filepath.Join(s.paths.BrainDir(), id)
	dinfo, err := os.Lstat(convDir)
	if err != nil || dinfo.Mode()&fs.ModeSymlink != 0 || !dinfo.IsDir() {
		return nil, fmt.Errorf("%w: %s", ErrUnknownSession, id)
	}
	tp := s.paths.TranscriptPath(id)
	finfo, err := os.Lstat(tp)
	if err != nil || !finfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrUnknownSession, id)
	}
	return parseEntries(tp, limit)
}

// SearchPrompts performs a case-insensitive substring search across all
// top-level session prompts, returning matches newest first. limit <= 0 means
// no limit.
func (s *Store) SearchPrompts(query string, limit int) []core.PromptHit {
	q := strings.ToLower(query)
	s.mu.Lock()
	prompts := s.prompts
	s.mu.Unlock()

	var out []core.PromptHit
	for _, h := range prompts {
		if strings.Contains(strings.ToLower(h.Text), q) {
			out = append(out, h)
			if limit > 0 && len(out) == limit {
				break
			}
		}
	}
	return out
}

// Daily returns usage for the last days local calendar days, oldest first,
// including days with no activity.
func (s *Store) Daily(days int) []core.DayUsage {
	if days <= 0 {
		return nil
	}
	y, m, d := s.now().Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	out := make([]core.DayUsage, days)
	idx := make(map[dayKey]int, days)
	for i := range out {
		date := today.AddDate(0, 0, i-days+1)
		out[i] = core.DayUsage{Date: date, Usage: map[string]core.Usage{}}
		idx[keyOf(date)] = i
	}

	type snap struct {
		id   string
		days dayBuckets
	}
	s.mu.Lock()
	snaps := make([]snap, 0, len(s.sums))
	for id, p := range s.sums {
		snaps = append(snaps, snap{id: id, days: p.days})
	}
	s.mu.Unlock()

	touched := make([]bool, days)
	for _, p := range snaps {
		clear(touched)
		for bucket, models := range p.days {
			if bucket == 0 {
				continue
			}
			i, ok := idx[keyOf(time.Unix(bucket, 0).In(time.Local))]
			if !ok {
				continue
			}
			for model, u := range models {
				out[i].Usage[model] = out[i].Usage[model].Add(u)
			}
			touched[i] = true
		}
		for i, ok := range touched {
			if ok {
				out[i].Sessions++
				out[i].SessionIDs = append(out[i].SessionIDs, p.id)
			}
		}
	}

	for i := range out {
		slices.Sort(out[i].SessionIDs)
		if c, ok := estimateCost(s.prices, out[i].Usage); ok {
			out[i].CostUSD = c
		}
	}
	return out
}

// Limits returns nil, time.Time{} because Antigravity CLI does not expose
// account rate-limit windows.
func (s *Store) Limits() ([]core.RateLimit, time.Time) {
	return nil, time.Time{}
}

// Subscribe delivers change events until cancel is called or the store is
// closed.
func (s *Store) Subscribe() (<-chan core.Event, func()) {
	return s.subs.subscribe()
}

// Close stops watchers and background goroutines and closes all subscriber
// channels. It is safe to call more than once.
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		close(s.done)
		if s.w != nil {
			s.closeErr = s.w.Close()
		}
		s.wg.Wait()
		s.readyOnce.Do(func() { close(s.ready) })
		s.subs.closeAll()
	})
	return s.closeErr
}

func (s *Store) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *Store) run() {
	defer s.wg.Done()
	s.addWatches()
	s.scan(true)

	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.done:
			return
		case <-s.kick:
			s.scan(false)
		case <-ticker.C:
			s.scan(false)
		}
	}
}

func (s *Store) scan(initial bool) {
	files, err := s.paths.Transcripts()
	if err != nil {
		s.log.Warn("agy: list transcripts", "err", err)
		if initial {
			s.mu.Lock()
			s.stats.ScanTime = time.Since(s.start)
			s.mu.Unlock()
			s.readyOnce.Do(func() { close(s.ready) })
		}
		return
	}

	nextCache := make(map[string]cachedEntry, len(files))
	parsedMap := make(map[string]parsedTranscript, len(files))
	metasMap := make(map[string][]SubagentMeta, len(files))
	changedTranscripts := map[string]bool{}

	var totalFiles, totalLines, totalSkipped int
	for _, tf := range files {
		if s.closed() {
			return
		}
		fi, err := os.Stat(tf.Path)
		if err != nil {
			continue
		}
		st := stampOf(fi)

		var pt parsedTranscript
		if prev, ok := s.cache[tf.SessionID]; ok && prev.parsed.stamp == st && prev.parsed.session.Path == tf.Path {
			pt = prev.parsed
		} else {
			pt, err = parseTranscript(tf.SessionID, tf.Path)
			if err != nil {
				s.log.Warn("agy: parse transcript", "path", tf.Path, "err", err)
				continue
			}
			if !initial {
				changedTranscripts[tf.SessionID] = true
			}
		}

		metas, err := ReadSubagentMetas(s.paths.SubagentsDir(tf.SessionID))
		if err != nil {
			s.log.Warn("agy: read subagent metas", "id", tf.SessionID, "err", err)
		}

		nextCache[tf.SessionID] = cachedEntry{parsed: pt}
		parsedMap[tf.SessionID] = pt
		metasMap[tf.SessionID] = metas
		totalFiles++
		totalLines += pt.lines
		totalSkipped += pt.skipped
	}
	s.cache = nextCache

	// Identify every conversation ID claimed as a subagent of another session,
	// breaking any mutual cycles so at least one root remains top-level.
	ids := make([]string, 0, len(parsedMap))
	for id := range parsedMap {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	isSubagent := resolveSubagents(ids, parsedMap, metasMap)

	proc, hasProc := s.procs.Find()
	now := s.now()
	var (
		procRes     *core.Resources
		sampledProc bool
	)

	newSums := make(map[string]published, len(ids))
	newSubPaths := make(map[string]string)
	var allPrompts []core.PromptHit
	for _, id := range ids {
		pt := parsedMap[id]
		if isSubagent[id] {
			if pt.session.Path != "" {
				newSubPaths[id] = pt.session.Path
			}
			continue
		}
		sess := cloneSession(pt.session)
		if sess.Usage == nil {
			sess.Usage = map[string]core.Usage{}
		}
		days := dayBuckets{}
		days.merge(pt.days)

		metas := metasMap[id]
		for _, m := range metas {
			if m.WorkspaceDir != "" {
				sess.ProjectDir = m.WorkspaceDir
				break
			}
		}

		visited := map[string]bool{id: true}
		sess.Subagents = foldSubagents(metas, parsedMap, metasMap, visited, sess.Usage, days)
		slices.SortFunc(sess.Subagents, func(a, b core.Subagent) int {
			if c := b.LastActivity.Compare(a.LastActivity); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})

		if cost, ok := estimateCost(s.prices, sess.Usage); ok {
			sess.CostUSD = cost
			sess.CostKind = core.CostEstimated
		} else {
			sess.CostUSD = 0
			sess.CostKind = core.CostNone
		}

		age := now.Sub(sess.LastActivity)
		isRunning := pt.lastStatus == "RUNNING" && age <= s.runningWindow
		if hasProc && (isRunning || age <= s.liveWindow) {
			status := core.StatusIdle
			if isRunning || age <= s.busyWindow {
				status = core.StatusBusy
			}
			if !sampledProc && s.resources != nil {
				procRes = s.resources.Sample(proc.PID)
				sampledProc = true
			}
			var resCopy *core.Resources
			if procRes != nil {
				r := *procRes
				resCopy = &r
			}
			sess.Live = &core.Live{
				PID:         proc.PID,
				Name:        proc.Name,
				Kind:        "interactive",
				Status:      status,
				StartedAt:   sess.StartedAt,
				StatusSince: sess.LastActivity,
				Resources:   resCopy,
			}
		} else {
			sess.Live = nil
		}

		newSums[id] = published{sum: sess, days: days}
		allPrompts = append(allPrompts, pt.prompts...)
	}

	slices.SortFunc(allPrompts, func(a, b core.PromptHit) int {
		if c := b.Time.Compare(a.Time); c != 0 {
			return c
		}
		return strings.Compare(a.SessionID, b.SessionID)
	})

	s.mu.Lock()
	oldSums := s.sums
	s.sums = newSums
	s.subPaths = newSubPaths
	s.sorted = nil
	s.prompts = allPrompts
	s.stats.Sessions = len(newSums)
	s.stats.Files = totalFiles
	s.stats.Lines = totalLines
	s.stats.Skipped = totalSkipped
	if initial {
		s.stats.ScanTime = time.Since(s.start)
	}
	s.mu.Unlock()

	if !initial {
		s.addWatches()
		s.notifyChanges(oldSums, newSums, changedTranscripts)
	} else {
		s.addWatches()
		s.readyOnce.Do(func() { close(s.ready) })
	}
}

func resolveSubagents(ids []string, parsedMap map[string]parsedTranscript, metasMap map[string][]SubagentMeta) map[string]bool {
	claimed := make(map[string]bool, len(ids))
	for _, parentID := range ids {
		for _, m := range metasMap[parentID] {
			if m.ConversationID != "" && m.ConversationID != parentID {
				claimed[m.ConversationID] = true
			}
		}
	}

	isSubagent := map[string]bool{}
	visited := make(map[string]bool, len(ids))
	markChildren := func(root string) {
		visited[root] = true
		queue := []string{root}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, m := range metasMap[cur] {
				cid := m.ConversationID
				if cid == "" || cid == cur || visited[cid] {
					continue
				}
				visited[cid] = true
				isSubagent[cid] = true
				queue = append(queue, cid)
			}
		}
	}

	// Start from true roots (never claimed by any other conversation).
	for _, id := range ids {
		if !claimed[id] {
			markChildren(id)
		}
	}

	// Break any pure cycle by picking the unvisited node with earliest StartedAt
	// (tie-broken by ID) as a root.
	byStart := slices.Clone(ids)
	slices.SortFunc(byStart, func(a, b string) int {
		if c := parsedMap[a].session.StartedAt.Compare(parsedMap[b].session.StartedAt); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	for _, id := range byStart {
		if !visited[id] {
			markChildren(id)
		}
	}
	return isSubagent
}

func foldSubagents(
	metas []SubagentMeta,
	parsedMap map[string]parsedTranscript,
	metasMap map[string][]SubagentMeta,
	visited map[string]bool,
	parentUsage map[string]core.Usage,
	parentDays dayBuckets,
) []core.Subagent {
	if len(metas) == 0 {
		return nil
	}
	var subs []core.Subagent
	for _, m := range metas {
		if m.ConversationID == "" || visited[m.ConversationID] {
			continue
		}
		visited[m.ConversationID] = true

		sub := core.Subagent{
			ID:          m.ConversationID,
			Type:        m.Type,
			Description: m.Role,
		}
		if child, ok := parsedMap[m.ConversationID]; ok {
			sub.Model = child.session.Model
			sub.LastActivity = child.session.LastActivity
			sub.Usage = child.session.TotalUsage()
			for model, u := range child.session.Usage {
				parentUsage[model] = parentUsage[model].Add(u)
			}
			parentDays.merge(child.days)

			if nested := metasMap[m.ConversationID]; len(nested) > 0 {
				nestedUsage := map[string]core.Usage{}
				nestedSubs := foldSubagents(nested, parsedMap, metasMap, visited, nestedUsage, parentDays)
				for model, u := range nestedUsage {
					parentUsage[model] = parentUsage[model].Add(u)
					sub.Usage = sub.Usage.Add(u)
				}
				for _, ns := range nestedSubs {
					if ns.LastActivity.After(sub.LastActivity) {
						sub.LastActivity = ns.LastActivity
					}
				}
			}
		}
		subs = append(subs, sub)
	}
	return subs
}

func (s *Store) notifyChanges(oldSums, newSums map[string]published, changedTranscripts map[string]bool) {
	for id := range changedTranscripts {
		if _, ok := newSums[id]; ok {
			s.subs.notify(core.Event{Kind: core.EntriesChanged, SessionID: id})
		}
	}

	var changedIDs []string
	for id, np := range newSums {
		op, ok := oldSums[id]
		if !ok || !reflect.DeepEqual(op.sum, np.sum) {
			changedIDs = append(changedIDs, id)
		}
	}
	for id := range oldSums {
		if _, ok := newSums[id]; !ok {
			changedIDs = append(changedIDs, id)
		}
	}

	if len(changedIDs) == 1 {
		s.subs.notify(core.Event{Kind: core.SessionsChanged, SessionID: changedIDs[0]})
	} else if len(changedIDs) > 1 {
		s.subs.notify(core.Event{Kind: core.SessionsChanged})
	}
}

func (s *Store) addWatches() {
	if s.w == nil {
		return
	}
	s.watchDir(s.paths.Dir)
	brain := s.paths.BrainDir()
	s.watchDir(brain)

	ents, err := os.ReadDir(brain)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		sessDir := filepath.Join(brain, e.Name())
		s.watchDir(sessDir)
		sysDir := filepath.Join(sessDir, ".system_generated")
		s.watchDir(sysDir)
		s.watchDir(filepath.Join(sysDir, "logs"))
		s.watchDir(filepath.Join(sysDir, "subagents"))
	}
}

func (s *Store) watchDir(dir string) {
	err := s.w.Add(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fsnotify.ErrClosed) {
		s.log.Warn("agy: watch", "dir", dir, "err", err)
	}
}

func (s *Store) watchTree(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			s.watchDir(p)
		}
		return nil
	})
}

func (s *Store) watch() {
	defer s.wg.Done()
	timer := time.NewTimer(s.tn.debounce)
	timer.Stop()
	armed := false
	arm := func() {
		if !armed {
			timer.Reset(s.tn.debounce)
			armed = true
		}
	}

	for {
		select {
		case <-s.done:
			timer.Stop()
			return
		case ev, ok := <-s.w.Events:
			if !ok {
				return
			}
			if s.onEvent(ev) {
				arm()
			}
		case err, ok := <-s.w.Errors:
			if !ok {
				return
			}
			s.log.Warn("agy: watch", "err", err)
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				arm()
			}
		case <-timer.C:
			armed = false
			select {
			case s.kick <- struct{}{}:
			default:
			}
		}
	}
}

func (s *Store) onEvent(ev fsnotify.Event) bool {
	name := filepath.Clean(ev.Name)
	brain := s.paths.BrainDir()
	if ev.Has(fsnotify.Create) {
		if fi, err := os.Lstat(name); err == nil && fi.IsDir() {
			if name == brain || strings.HasPrefix(name, brain+string(filepath.Separator)) {
				s.watchTree(name)
			}
		}
	}
	if !ev.Has(fsnotify.Create | fsnotify.Write | fsnotify.Remove | fsnotify.Rename) {
		return false
	}
	return name == brain || strings.HasPrefix(name, brain+string(filepath.Separator))
}
