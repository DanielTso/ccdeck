package index

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DanielTso/ccdeck/internal/core"
)

type fakeReadyStore struct {
	mu       sync.Mutex
	sessions map[string]core.Session
	entries  map[string][]core.Entry
	prompts  []core.PromptHit
	daily    []core.DayUsage
	limits   []core.RateLimit
	limitsAt time.Time

	ready     chan struct{}
	readyOnce sync.Once
	subs      subscribers

	closeErr    error
	closeCalls  int
	lastLimit   int
	lastEntries struct {
		id    string
		limit int
	}
}

func newFakeReadyStore() *fakeReadyStore {
	return &fakeReadyStore{
		sessions: map[string]core.Session{},
		entries:  map[string][]core.Entry{},
		ready:    make(chan struct{}),
	}
}

func (f *fakeReadyStore) markReady() {
	f.readyOnce.Do(func() { close(f.ready) })
}

func (f *fakeReadyStore) Ready() <-chan struct{} { return f.ready }

func (f *fakeReadyStore) Sessions() []core.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]core.Session, 0, len(f.sessions))
	for _, s := range f.sessions {
		out = append(out, s)
	}
	return out
}

func (f *fakeReadyStore) Session(id string) (core.Session, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[id]
	return s, ok
}

func (f *fakeReadyStore) Entries(id string, limit int) ([]core.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastEntries.id = id
	f.lastEntries.limit = limit
	ents, ok := f.entries[id]
	if !ok {
		return nil, ErrUnknownSession
	}
	if limit > 0 && len(ents) > limit {
		return slices.Clone(ents[len(ents)-limit:]), nil
	}
	return slices.Clone(ents), nil
}

func (f *fakeReadyStore) SearchPrompts(query string, limit int) []core.PromptHit {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastLimit = limit
	q := strings.ToLower(query)
	var out []core.PromptHit
	for _, p := range f.prompts {
		if strings.Contains(strings.ToLower(p.Text), q) {
			out = append(out, p)
			if limit > 0 && len(out) == limit {
				break
			}
		}
	}
	return out
}

func (f *fakeReadyStore) Daily(_ int) []core.DayUsage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.daily)
}

func (f *fakeReadyStore) Subscribe() (<-chan core.Event, func()) {
	return f.subs.subscribe()
}

func (f *fakeReadyStore) Limits() ([]core.RateLimit, time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.limits), f.limitsAt
}

func (f *fakeReadyStore) Close() error {
	f.mu.Lock()
	f.closeCalls++
	err := f.closeErr
	f.mu.Unlock()
	f.markReady()
	f.subs.closeAll()
	return err
}

func TestMultiStoreReady(t *testing.T) {
	t.Run("empty or nil stores are immediately ready", func(t *testing.T) {
		var typedNil *Store
		m := NewMulti(nil, typedNil)
		defer func() { _ = m.Close() }()
		select {
		case <-m.Ready():
		case <-time.After(time.Second):
			t.Fatal("expected Ready to be closed immediately")
		}
	})

	t.Run("waits until all child stores are ready", func(t *testing.T) {
		s1 := newFakeReadyStore()
		s2 := newFakeReadyStore()
		m := NewMulti(nil, s1, s2)
		defer func() { _ = m.Close() }()

		s1.markReady()
		select {
		case <-m.Ready():
			t.Fatal("Ready closed while s2 is not ready")
		case <-time.After(30 * time.Millisecond):
		}

		s2.markReady()
		select {
		case <-m.Ready():
		case <-time.After(time.Second):
			t.Fatal("Ready did not close after all children became ready")
		}
	})

	t.Run("Close closes Ready even if a child is not ready", func(t *testing.T) {
		s1 := newFakeReadyStore()
		m := NewMulti(s1)
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-m.Ready():
		case <-time.After(time.Second):
			t.Fatal("Ready did not close on Close")
		}
	})
}

func TestMultiStoreSessionsAndRouting(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	s1 := newFakeReadyStore()
	s2 := newFakeReadyStore()
	s1.markReady()
	s2.markReady()

	s1.sessions["b"] = core.Session{ID: "b", Source: "claude", LastActivity: now}
	s1.sessions["dup"] = core.Session{ID: "dup", Source: "claude", Title: "from-s1", LastActivity: now.Add(-time.Minute)}
	s2.sessions["a"] = core.Session{ID: "a", Source: "agy", LastActivity: now}
	s2.sessions["c"] = core.Session{ID: "c", Source: "agy", LastActivity: now.Add(time.Minute)}
	s2.sessions["dup"] = core.Session{ID: "dup", Source: "agy", Title: "from-s2", LastActivity: now.Add(-2 * time.Minute)}

	s1.entries["b"] = []core.Entry{{Kind: core.EntryPrompt, Text: "hi"}, {Kind: core.EntryText, Text: "hello"}}
	s1.entries["dup"] = []core.Entry{{Kind: core.EntryPrompt, Text: "s1-entry"}}
	s2.entries["dup"] = []core.Entry{{Kind: core.EntryPrompt, Text: "s2-entry"}}

	m := NewMulti(s1, s2)
	defer func() { _ = m.Close() }()

	got := m.Sessions()
	wantIDs := []string{"c", "a", "b", "dup", "dup"}
	gotIDs := make([]string, len(got))
	for i, s := range got {
		gotIDs[i] = s.ID
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("Sessions order = %v, want %v", gotIDs, wantIDs)
	}

	// Session checks child stores in order and returns the first match.
	dup, ok := m.Session("dup")
	if !ok || dup.Title != "from-s1" {
		t.Fatalf("Session(dup) = (%+v, %v), want from-s1", dup, ok)
	}
	if _, ok := m.Session("missing"); ok {
		t.Fatal("Session(missing) = true, want false")
	}

	// Entries routes to the first store where Session(id) is true and passes limit.
	ents, err := m.Entries("b", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Text != "hello" || s1.lastEntries.limit != 1 {
		t.Fatalf("Entries(b, 1) = %+v (recorded limit=%d)", ents, s1.lastEntries.limit)
	}
	dupEnts, err := m.Entries("dup", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(dupEnts) != 1 || dupEnts[0].Text != "s1-entry" {
		t.Fatalf("Entries(dup) = %+v, want s1-entry", dupEnts)
	}

	_, err = m.Entries("nope", 10)
	if !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("Entries(nope) err = %v, want ErrUnknownSession", err)
	}
}

func TestMultiStoreSearchPrompts(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	s1 := newFakeReadyStore()
	s2 := newFakeReadyStore()
	s1.markReady()
	s2.markReady()

	s1.prompts = []core.PromptHit{
		{SessionID: "s-b", Time: t0, Text: "fix bug"},
		{SessionID: "s-1", Time: t0.Add(-time.Minute), Text: "fix old"},
	}
	s2.prompts = []core.PromptHit{
		{SessionID: "s-a", Time: t0, Text: "fix test"},
		{SessionID: "s-2", Time: t0.Add(time.Minute), Text: "fix newest"},
	}

	m := NewMulti(s1, s2)
	defer func() { _ = m.Close() }()

	hits := m.SearchPrompts("fix", 3)
	if s1.lastLimit != 3 || s2.lastLimit != 3 {
		t.Fatalf("child limits = (%d, %d), want (3, 3)", s1.lastLimit, s2.lastLimit)
	}
	if len(hits) != 3 {
		t.Fatalf("len(hits) = %d, want 3", len(hits))
	}
	gotIDs := []string{hits[0].SessionID, hits[1].SessionID, hits[2].SessionID}
	wantIDs := []string{"s-2", "s-a", "s-b"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("hits order = %v, want %v", gotIDs, wantIDs)
	}

	all := m.SearchPrompts("fix", 0)
	if len(all) != 4 || all[3].SessionID != "s-1" {
		t.Fatalf("SearchPrompts(0) = %+v", all)
	}
}

func TestMultiStoreDaily(t *testing.T) {
	t.Run("days <= 0 returns nil", func(t *testing.T) {
		m := NewMulti(newFakeReadyStore())
		defer func() { _ = m.Close() }()
		if got := m.Daily(0); got != nil {
			t.Fatalf("Daily(0) = %+v, want nil", got)
		}
		if got := m.Daily(-2); got != nil {
			t.Fatalf("Daily(-2) = %+v, want nil", got)
		}
	})

	t.Run("zero child stores returns days empty local entries", func(t *testing.T) {
		m := NewMulti()
		defer func() { _ = m.Close() }()
		got := m.Daily(3)
		if len(got) != 3 {
			t.Fatalf("len(Daily(3)) = %d, want 3", len(got))
		}
		y, mo, d := time.Now().Date()
		today := time.Date(y, mo, d, 0, 0, 0, 0, time.Local)
		for i, du := range got {
			wantDate := today.AddDate(0, 0, i-2)
			if !du.Date.Equal(wantDate) {
				t.Errorf("day %d Date = %v, want %v", i, du.Date, wantDate)
			}
			if du.Usage == nil || len(du.Usage) != 0 || du.Sessions != 0 || du.CostUSD != 0 {
				t.Errorf("day %d not empty: %+v", i, du)
			}
		}
	})

	t.Run("merges usage, cost, and deduplicates SessionIDs per day", func(t *testing.T) {
		y, mo, d := time.Now().Date()
		today := time.Date(y, mo, d, 0, 0, 0, 0, time.Local)
		yesterday := today.AddDate(0, 0, -1)

		s1 := newFakeReadyStore()
		s2 := newFakeReadyStore()
		s1.markReady()
		s2.markReady()

		s1.daily = []core.DayUsage{
			{
				Date:       yesterday,
				Usage:      map[string]core.Usage{"m1": {Input: 10, Output: 5}},
				CostUSD:    1.25,
				Sessions:   2,
				SessionIDs: []string{"s2", "s1"},
			},
			{
				Date:       today,
				Usage:      map[string]core.Usage{"m1": {Input: 20}},
				CostUSD:    0.50,
				Sessions:   1,
				SessionIDs: []string{"s1"},
			},
		}
		s2.daily = []core.DayUsage{
			{
				Date:       yesterday,
				Usage:      map[string]core.Usage{"m1": {Input: 3, Output: 2}, "m2": {Input: 7}},
				CostUSD:    0.75,
				Sessions:   2,
				SessionIDs: []string{"s1", "s3"},
			},
		}

		m := NewMulti(s1, s2)
		defer func() { _ = m.Close() }()
		got := m.Daily(2)
		if len(got) != 2 {
			t.Fatalf("len(Daily(2)) = %d, want 2", len(got))
		}

		yDay := got[0]
		if !yDay.Date.Equal(yesterday) {
			t.Fatalf("got[0].Date = %v, want %v", yDay.Date, yesterday)
		}
		if yDay.Usage["m1"] != (core.Usage{Input: 13, Output: 7}) {
			t.Errorf("m1 usage = %+v", yDay.Usage["m1"])
		}
		if yDay.Usage["m2"] != (core.Usage{Input: 7}) {
			t.Errorf("m2 usage = %+v", yDay.Usage["m2"])
		}
		if yDay.CostUSD != 2.0 {
			t.Errorf("CostUSD = %v, want 2.0", yDay.CostUSD)
		}
		if !reflect.DeepEqual(yDay.SessionIDs, []string{"s1", "s2", "s3"}) || yDay.Sessions != 3 {
			t.Errorf("SessionIDs = %v (Sessions=%d), want [s1 s2 s3] (3)", yDay.SessionIDs, yDay.Sessions)
		}

		tDay := got[1]
		if tDay.Usage["m1"] != (core.Usage{Input: 20}) || tDay.CostUSD != 0.50 || tDay.Sessions != 1 {
			t.Errorf("today = %+v", tDay)
		}
	})

	t.Run("incomplete cost on any child zeroes day CostUSD and merges extraSessions", func(t *testing.T) {
		y, mo, d := time.Now().Date()
		today := time.Date(y, mo, d, 0, 0, 0, 0, time.Local)
		yesterday := today.AddDate(0, 0, -1)

		storeA := newFakeReadyStore()
		storeB := newFakeReadyStore()
		storeA.markReady()
		storeB.markReady()

		storeA.daily = []core.DayUsage{
			{
				Date:       today,
				Usage:      map[string]core.Usage{"claude-sonnet": {Input: 100}},
				CostUSD:    1.50,
				Sessions:   1,
				SessionIDs: []string{"s-a"},
			},
			{
				Date:       yesterday,
				Usage:      map[string]core.Usage{"claude-sonnet": {Input: 50}},
				CostUSD:    0.40,
				Sessions:   1,
				SessionIDs: []string{"s-y"},
			},
		}
		storeB.daily = []core.DayUsage{
			{
				Date:     today,
				Usage:    map[string]core.Usage{"unpriced-agy": {Input: 200}},
				CostUSD:  0,
				Sessions: 2, // no SessionIDs: counted via extraSessions
			},
			{
				Date:     yesterday,
				Usage:    map[string]core.Usage{"zero-usage": {}},
				CostUSD:  0,
				Sessions: 0,
			},
		}

		m := NewMulti(storeA, storeB)
		defer func() { _ = m.Close() }()
		got := m.Daily(2)
		if len(got) != 2 {
			t.Fatalf("len(Daily(2)) = %d, want 2", len(got))
		}
		if got[0].CostUSD != 0.40 || got[0].Sessions != 1 {
			t.Errorf("yesterday = %+v, want CostUSD=0.40 Sessions=1", got[0])
		}
		if got[1].CostUSD != 0 {
			t.Errorf("today CostUSD = %v, want 0 when storeB has unpriced usage", got[1].CostUSD)
		}
		if got[1].Sessions != 3 || !reflect.DeepEqual(got[1].SessionIDs, []string{"s-a"}) {
			t.Errorf("today Sessions = %d SessionIDs = %v, want 3 and [s-a]", got[1].Sessions, got[1].SessionIDs)
		}
	})
}

func TestMultiStoreLimits(t *testing.T) {
	t1 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	t3 := t2.Add(5 * time.Minute)

	s1 := newFakeReadyStore()
	s2 := newFakeReadyStore()
	s3 := newFakeReadyStore()
	s1.markReady()
	s2.markReady()
	s3.markReady()

	m := NewMulti(s1, s2, s3)
	defer func() { _ = m.Close() }()

	if lims, at := m.Limits(); len(lims) != 0 || !at.IsZero() {
		t.Fatalf("empty Limits = (%+v, %v)", lims, at)
	}

	s1.limits = []core.RateLimit{{Window: "5h", UsedPercent: 20}}
	s1.limitsAt = t2
	s2.limits = []core.RateLimit{{Window: "5h", UsedPercent: 10}}
	s2.limitsAt = t1
	// s3 has newer timestamp but empty limits, so it must be ignored.
	s3.limitsAt = t3

	lims, at := m.Limits()
	if !at.Equal(t2) || len(lims) != 1 || lims[0].UsedPercent != 20 {
		t.Fatalf("Limits = (%+v, %v), want 20%% at %v", lims, at, t2)
	}
}

func TestMultiStoreSubscribeAndClose(t *testing.T) {
	s1 := newFakeReadyStore()
	s2 := newFakeReadyStore()
	s1.markReady()
	s2.markReady()

	err1 := errors.New("close err 1")
	err2 := errors.New("close err 2")
	s1.closeErr = err1
	s2.closeErr = err2

	m := NewMulti(s1, s2)
	ch, cancel := m.Subscribe()
	defer cancel()

	s1.subs.notify(core.Event{Kind: core.EntriesChanged, SessionID: "s1"})
	s2.subs.notify(core.Event{Kind: core.SessionsChanged, SessionID: "s2"})

	seen := map[core.Event]bool{}
	deadline := time.After(time.Second)
	for len(seen) < 2 {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("subscription closed unexpectedly")
			}
			seen[ev] = true
		case <-deadline:
			t.Fatalf("timed out waiting for events; got %+v", seen)
		}
	}

	// Concurrent Subscribe/notify/Close under -race.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 20 {
			s1.subs.notify(core.Event{Kind: core.SessionsChanged, SessionID: "s1"})
			s2.subs.notify(core.Event{Kind: core.EntriesChanged, SessionID: "s2"})
		}
	}()
	wg.Wait()

	closeErr := m.Close()
	if !errors.Is(closeErr, err1) || !errors.Is(closeErr, err2) {
		t.Fatalf("Close() err = %v, want both err1 and err2", closeErr)
	}
	// Idempotent second Close.
	if err := m.Close(); !errors.Is(err, err1) || !errors.Is(err, err2) {
		t.Fatalf("second Close() err = %v", err)
	}
	if s1.closeCalls != 1 || s2.closeCalls != 1 {
		t.Fatalf("child close calls = (%d, %d), want (1, 1)", s1.closeCalls, s2.closeCalls)
	}

	// Subscriber channel must close after Close.
	drainDone := time.After(time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				goto drained
			}
		case <-drainDone:
			t.Fatal("subscriber channel did not close after MultiStore.Close")
		}
	}
drained:

	// Subscribing after Close returns a closed channel.
	ch2, cancel2 := m.Subscribe()
	defer cancel2()
	if _, ok := <-ch2; ok {
		t.Fatal("expected channel from closed MultiStore to be closed")
	}
}

type customErrReadyStore struct {
	*fakeReadyStore
	entriesErr error
}

func (c *customErrReadyStore) Entries(id string, limit int) ([]core.Entry, error) {
	ents, err := c.fakeReadyStore.Entries(id, limit)
	if errors.Is(err, ErrUnknownSession) && c.entriesErr != nil {
		return nil, c.entriesErr
	}
	return ents, err
}

func TestMultiStoreSubagentEntries(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	s1Base := newFakeReadyStore()
	s1Base.sessions["top1"] = core.Session{ID: "top1", LastActivity: t0}
	s1Base.entries["top1"] = []core.Entry{{Kind: core.EntryPrompt, Text: "p1"}}
	s1Base.markReady()
	s1 := &customErrReadyStore{
		fakeReadyStore: s1Base,
		entriesErr:     errors.New("agy: unknown session: missing"),
	}

	s2 := newFakeReadyStore()
	s2.sessions["top2"] = core.Session{ID: "top2", LastActivity: t0}
	s2.entries["sub-in-s2"] = []core.Entry{
		{Kind: core.EntryPrompt, Text: "sub1"},
		{Kind: core.EntryText, Text: "sub2"},
	}
	s2.markReady()

	m := NewMulti(s1, s2)
	defer func() { _ = m.Close() }()

	ents, err := m.Entries("sub-in-s2", 0)
	if err != nil {
		t.Fatalf("Entries(sub-in-s2) err = %v", err)
	}
	if len(ents) != 2 || ents[0].Text != "sub1" || ents[1].Text != "sub2" {
		t.Fatalf("Entries(sub-in-s2) = %+v", ents)
	}

	limited, err := m.Entries("sub-in-s2", 1)
	if err != nil || len(limited) != 1 || limited[0].Text != "sub2" {
		t.Fatalf("Entries(sub-in-s2, 1) = %+v, err=%v", limited, err)
	}

	if _, err := m.Entries("missing", 0); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("Entries(missing) err = %v, want ErrUnknownSession", err)
	}

	// Non-unknown errors from a child store must propagate immediately.
	ioErr := errors.New("disk read failed")
	s1.entriesErr = ioErr
	if _, err := m.Entries("sub-in-s2", 0); !errors.Is(err, ioErr) {
		t.Fatalf("Entries with ioErr = %v, want %v", err, ioErr)
	}
}
