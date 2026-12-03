package index

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DanielTso/ccdeck/internal/core"
)

// ReadyStore is a core.Store whose initial start-up scan readiness can be
// awaited via Ready.
type ReadyStore interface {
	core.Store
	Ready() <-chan struct{}
}

// MultiStore combines several ReadyStores into a single ReadyStore.
type MultiStore struct {
	stores  []ReadyStore
	cancels []func()

	subs subscribers

	ready     chan struct{}
	done      chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

var _ ReadyStore = (*MultiStore)(nil)

func isNilStore(s ReadyStore) bool {
	if s == nil {
		return true
	}
	v := reflect.ValueOf(s)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// NewMulti returns a ReadyStore that merges sessions, entries, prompt search,
// daily usage, rate limits, and change events across all non-nil stores.
func NewMulti(stores ...ReadyStore) *MultiStore {
	filtered := make([]ReadyStore, 0, len(stores))
	for _, st := range stores {
		if !isNilStore(st) {
			filtered = append(filtered, st)
		}
	}

	m := &MultiStore{
		stores:  filtered,
		cancels: make([]func(), 0, len(filtered)),
		ready:   make(chan struct{}),
		done:    make(chan struct{}),
	}

	if len(m.stores) == 0 {
		close(m.ready)
		return m
	}

	m.wg.Go(func() {
		defer close(m.ready)
		for _, st := range m.stores {
			select {
			case <-st.Ready():
			case <-m.done:
				return
			}
		}
	})

	for _, st := range m.stores {
		ch, cancel := st.Subscribe()
		m.cancels = append(m.cancels, cancel)
		m.wg.Go(func() {
			for {
				select {
				case ev, ok := <-ch:
					if !ok {
						return
					}
					m.subs.notify(ev)
				case <-m.done:
					return
				}
			}
		})
	}

	return m
}

// Ready is closed once every child store's Ready channel has closed, or when
// Close is called.
func (m *MultiStore) Ready() <-chan struct{} {
	return m.ready
}

// Sessions returns a snapshot of all child stores' sessions, sorted by
// LastActivity descending with ID ascending as tie-breaker.
func (m *MultiStore) Sessions() []core.Session {
	var all []core.Session
	for _, st := range m.stores {
		all = append(all, st.Sessions()...)
	}
	slices.SortFunc(all, func(a, b core.Session) int {
		if c := b.LastActivity.Compare(a.LastActivity); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return all
}

// Session checks child stores in order and returns the first match.
func (m *MultiStore) Session(id string) (core.Session, bool) {
	for _, st := range m.stores {
		if s, ok := st.Session(id); ok {
			return s, true
		}
	}
	return core.Session{}, false
}

// Entries routes to the first child store that knows id (either as a
// top-level session or as a subagent transcript), or returns ErrUnknownSession
// when none does.
func (m *MultiStore) Entries(id string, limit int) ([]core.Entry, error) {
	for _, st := range m.stores {
		if _, ok := st.Session(id); ok {
			return st.Entries(id, limit)
		}
	}
	for _, st := range m.stores {
		ents, err := st.Entries(id, limit)
		if err == nil {
			return ents, nil
		}
		if !isUnknownSessionErr(err) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrUnknownSession, id)
}

func isUnknownSessionErr(err error) bool {
	return errors.Is(err, ErrUnknownSession) || strings.Contains(err.Error(), "unknown session")
}

// SearchPrompts merges prompt hits across child stores, sorted newest first
// (tie-broken by SessionID ascending) and truncated to limit when limit > 0.
func (m *MultiStore) SearchPrompts(query string, limit int) []core.PromptHit {
	var all []core.PromptHit
	for _, st := range m.stores {
		all = append(all, st.SearchPrompts(query, limit)...)
	}
	slices.SortFunc(all, func(a, b core.PromptHit) int {
		if a.Time.After(b.Time) {
			return -1
		}
		if b.Time.After(a.Time) {
			return 1
		}
		return strings.Compare(a.SessionID, b.SessionID)
	})
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all
}

// Daily merges daily usage day-by-day over the last days local calendar days,
// oldest first.
func (m *MultiStore) Daily(days int) []core.DayUsage {
	if days <= 0 {
		return nil
	}
	y, mo, d := time.Now().Date()
	today := time.Date(y, mo, d, 0, 0, 0, 0, time.Local)
	out := make([]core.DayUsage, days)
	idx := make(map[dayKey]int, days)
	for i := range out {
		date := today.AddDate(0, 0, i-days+1)
		out[i] = core.DayUsage{
			Date:  date,
			Usage: map[string]core.Usage{},
		}
		idx[keyOf(date)] = i
	}

	incomplete := make([]bool, days)
	extraSessions := make([]int, days)
	for _, st := range m.stores {
		for _, du := range st.Daily(days) {
			i, ok := idx[keyOf(du.Date.In(time.Local))]
			if !ok {
				continue
			}
			for model, u := range du.Usage {
				out[i].Usage[model] = out[i].Usage[model].Add(u)
			}
			if hasUsage(du.Usage) && du.CostUSD == 0 {
				incomplete[i] = true
			}
			out[i].CostUSD += du.CostUSD
			if len(du.SessionIDs) > 0 {
				out[i].SessionIDs = append(out[i].SessionIDs, du.SessionIDs...)
			} else if du.Sessions > 0 {
				extraSessions[i] += du.Sessions
			}
		}
	}

	for i := range out {
		if incomplete[i] {
			out[i].CostUSD = 0
		}
		if len(out[i].SessionIDs) > 0 {
			slices.Sort(out[i].SessionIDs)
			out[i].SessionIDs = slices.Compact(out[i].SessionIDs)
		}
		out[i].Sessions = len(out[i].SessionIDs) + extraSessions[i]
	}
	return out
}

func hasUsage(usage map[string]core.Usage) bool {
	for _, u := range usage {
		if u != (core.Usage{}) {
			return true
		}
	}
	return false
}

// Subscribe delivers coalesced change events from all child stores until
// cancel or Close is called.
func (m *MultiStore) Subscribe() (<-chan core.Event, func()) {
	return m.subs.subscribe()
}

// Limits returns the freshest non-empty rate-limit snapshot across child stores.
func (m *MultiStore) Limits() ([]core.RateLimit, time.Time) {
	var best []core.RateLimit
	var bestAt time.Time
	for _, st := range m.stores {
		limits, at := st.Limits()
		if len(limits) == 0 {
			continue
		}
		if len(best) == 0 || at.After(bestAt) {
			best = limits
			bestAt = at
		}
	}
	if len(best) == 0 {
		return nil, time.Time{}
	}
	return slices.Clone(best), bestAt
}

// Close stops fan-in goroutines, cancels child subscriptions, closes
// subscribers, and closes all child stores. It is safe to call more than once.
func (m *MultiStore) Close() error {
	m.closeOnce.Do(func() {
		close(m.done)
		for _, cancel := range m.cancels {
			cancel()
		}
		m.wg.Wait()
		m.subs.closeAll()
		errs := make([]error, 0, len(m.stores))
		for _, st := range m.stores {
			if err := st.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		m.closeErr = errors.Join(errs...)
	})
	return m.closeErr
}
