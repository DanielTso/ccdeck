package tui

import (
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/DanielTso/ccdeck/internal/core"
)

// liveView is a grid of panes, each following one live session.
//
// Pane assignment is stable: a pane keeps its session for as long as the
// session exists, live or ended, so panes never trade places as activity
// changes. A live session without a pane gets a new pane while there are
// fewer than wanted, else the pane of an ended session (never the focused
// one), waiting sessions before the others. Live sessions that still do not
// fit are listed on the strip under the grid, waiting ones first.
//
// The assignment is kept for every pane wanted, and the window shows as
// many as fit: a smaller window hides the last panes but keeps the focused
// one on screen, and a larger one brings them back where they were. The
// grid never has more panes than sessions to show.
type liveView struct {
	env     *env
	w, h    int
	visible bool

	assigned    []string // session id per pane wanted, in pane order; no blanks
	slots       []string // the panes on screen: assigned, as many as fit
	focus       int      // index into slots
	focusID     string   // the focused session, which focus follows
	zoom        bool
	pinned      map[string]bool
	lastClickID string
	lastClickAt time.Time

	panes   map[string]*livePane
	nextSeq int
}

// livePane holds the conversation state for one assigned pane.
// A pane scrolled up holds still: its newest entries wait in held until
// it is back at the bottom.
type livePane struct {
	entries []core.Entry
	held    []core.Entry
	loadErr error
	seq     int // latest load asked, to drop stale results
	loaded  bool
	dirty   bool // entries changed while hidden
	back    int  // lines scrolled up from the bottom
}

type liveEntriesMsg struct {
	id      string
	seq     int
	entries []core.Entry
	err     error
}

const (
	liveTail  = 200 // entries fetched per pane
	minPaneW  = 46
	minPaneH  = 8
	maxPanes  = 16
	stripRows = 1
)

func newLiveView(e *env) *liveView {
	return &liveView{
		env:    e,
		pinned: map[string]bool{},
		panes:  map[string]*livePane{},
	}
}

func (v *liveView) wantPanes() int {
	if v.env.layout.LivePanes <= 0 {
		return defaultLivePanes
	}
	return min(v.env.layout.LivePanes, maxPanes)
}

func (v *liveView) paneState(id string) *livePane {
	p := v.panes[id]
	if p == nil {
		p = &livePane{}
		v.panes[id] = p
	}
	return p
}

func (v *liveView) Init() tea.Cmd {
	v.assign()
	return nil
}

func (v *liveView) SetSize(w, h int) tea.Cmd {
	v.w, v.h = w, h
	v.assign()
	return v.loadMissing()
}

func (v *liveView) Capturing() bool { return false }

func (v *liveView) Show(visible bool) tea.Cmd {
	v.visible = visible
	if !visible {
		return nil
	}
	var cmds []tea.Cmd
	for _, id := range v.slots {
		if p := v.panes[id]; p != nil && p.dirty {
			cmds = append(cmds, v.load(id))
		}
	}
	return tea.Batch(append(cmds, v.loadMissing())...)
}

func (v *liveView) Hints() []key.Binding {
	k := v.env.keys
	resume := withDesc(k.Resume, "focus")
	if s, ok := v.Selected(); ok && s.Live == nil {
		resume = withDesc(k.Resume, "resume")
	}
	zoom := k.Zoom
	if v.zoom {
		zoom = withDesc(k.Zoom, "unzoom")
	}
	return []key.Binding{resume, k.NextPane, zoom, k.MorePanes, k.FewerPanes, k.Open}
}

// Selected is the session in the focused pane.
func (v *liveView) Selected() (core.Session, bool) {
	if v.focus < len(v.slots) {
		return v.env.session(v.slots[v.focus])
	}
	return core.Session{}, false
}

func (v *liveView) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case sessionsMsg:
		return v.reassign()
	case entriesChangedMsg:
		if !slices.Contains(v.slots, msg.id) {
			return nil
		}
		if !v.visible {
			v.paneState(msg.id).dirty = true
			return nil
		}
		return v.load(msg.id)
	case liveEntriesMsg:
		p := v.panes[msg.id]
		if p == nil || msg.seq != p.seq {
			return nil
		}
		p.loadErr = msg.err
		if msg.err == nil {
			p.loaded = true
			if p.back > 0 {
				p.held = msg.entries
			} else {
				p.entries = msg.entries
			}
		}
	case tea.KeyPressMsg:
		return v.key(msg)
	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft {
			return nil
		}
		if i := v.paneAt(msg.X, msg.Y); i >= 0 {
			id := v.slots[i]
			now := v.env.now()
			if i == v.focus && v.lastClickID == id && !v.lastClickAt.IsZero() && now.Sub(v.lastClickAt) <= 400*time.Millisecond {
				v.lastClickID, v.lastClickAt = "", time.Time{}
				if s, ok := v.env.session(id); ok {
					return func() tea.Msg { return openTabMsg{id: s.ID, title: s.Title} }
				}
			}
			v.lastClickID, v.lastClickAt = id, now
			v.setFocus(i)
		}
	case tea.MouseWheelMsg:
		// The pane scrolled is the one the keys then act on, so its
		// "end to follow" works.
		if i := v.paneAt(msg.X, msg.Y); i >= 0 {
			v.setFocus(i)
			v.scroll(i, -wheelDelta(msg))
		}
	}
	return nil
}

// setFocus focuses pane i, and so its session.
func (v *liveView) setFocus(i int) {
	if i < 0 || i >= len(v.slots) {
		return
	}
	v.focus, v.focusID = i, v.slots[i]
}

func (v *liveView) key(msg tea.KeyPressMsg) tea.Cmd {
	k := v.env.keys
	n := len(v.slots)
	f := v.focus
	page := max(v.paneBodyH(f)/2, 1)
	switch {
	case key.Matches(msg, k.NextPane):
		if n > 0 {
			v.setFocus((v.focus + 1) % n)
		}
	case key.Matches(msg, k.PrevPane):
		if n > 0 {
			v.setFocus((v.focus + n - 1) % n)
		}
	case key.Matches(msg, k.Zoom):
		v.zoom = !v.zoom && n > 0
	case key.Matches(msg, k.MorePanes):
		want := v.wantPanes()
		if want >= maxPanes {
			return nil
		}
		want++
		if n := v.fit(want); n < want {
			v.env.layout.LivePanes = n
			return tea.Batch(v.reassign(), status("%d %s fit in this window", n, plural(n, "pane", "panes")))
		}
		v.env.layout.LivePanes = want
		cmd := v.reassign()
		if len(v.slots) < want {
			return tea.Batch(cmd, status("Up to %d panes: one opens for each live session", want))
		}
		return cmd
	case key.Matches(msg, k.FewerPanes):
		if len(v.slots) > 1 {
			v.env.layout.LivePanes = len(v.slots) - 1
			return v.reassign()
		}
	case key.Matches(msg, k.LiveLayout):
		v.env.layout.LiveLayout = cycleChoice(liveLayoutModes, v.env.layout.LiveLayout, 1)
		return tea.Batch(v.reassign(), status("Layout: %s", v.env.layout.LiveLayout))
	case key.Matches(msg, k.PinPane):
		if s, ok := v.Selected(); ok {
			v.pinned[s.ID] = !v.pinned[s.ID]
			if v.pinned[s.ID] {
				return status("Pinned %s", quote(s.Title))
			}
			delete(v.pinned, s.ID)
			return status("Unpinned %s", quote(s.Title))
		}
	case key.Matches(msg, k.SwapLeft):
		return v.swapFocused(-1)
	case key.Matches(msg, k.SwapRight):
		return v.swapFocused(1)
	case key.Matches(msg, k.ShrinkSplit):
		v.env.layout.PreviewRatio = clampPreviewRatio(v.env.layout.PreviewRatio - 0.05)
		return func() tea.Msg { return layoutChangedMsg{} }
	case key.Matches(msg, k.GrowSplit):
		v.env.layout.PreviewRatio = clampPreviewRatio(v.env.layout.PreviewRatio + 0.05)
		return func() tea.Msg { return layoutChangedMsg{} }
	case key.Matches(msg, k.Resume):
		if s, ok := v.Selected(); ok {
			return resumeOrFocus(v.env, s)
		}
	case key.Matches(msg, k.Up):
		v.scroll(f, 1)
	case key.Matches(msg, k.Down):
		v.scroll(f, -1)
	case key.Matches(msg, k.PageUp):
		v.scroll(f, page)
	case key.Matches(msg, k.PageDown):
		v.scroll(f, -page)
	case key.Matches(msg, k.Top):
		v.scroll(f, math.MaxInt/2)
	case key.Matches(msg, k.Bottom):
		v.scroll(f, math.MinInt/2)
	case key.Matches(msg, k.Back):
		if v.zoom {
			v.zoom = false
			return nil
		}
		return goBack
	}
	return nil
}

// scroll moves pane i's view d lines up (negative: down), clamped to what
// it holds. Reaching the bottom releases any held entries.
func (v *liveView) scroll(i, d int) {
	if i < 0 || i >= len(v.slots) || v.slots[i] == "" {
		return
	}
	id := v.slots[i]
	p := v.paneState(id)
	bodyH := v.paneBodyH(i)
	b := max(p.back+d, 0)
	if b > 0 {
		b = min(b, liveTail*20) // more than any tail holds; the line below clamps exactly
		lines := convoTail(v.env.st, p.entries, nil, v.paneTextW(i), bodyH+b)
		b = min(b, max(len(lines)-bodyH, 0))
	}
	p.back = b
	if b == 0 && p.held != nil {
		p.entries = p.held
		p.held = nil
	}
}

func (v *liveView) load(id string) tea.Cmd {
	v.nextSeq++
	p := v.paneState(id)
	p.seq = v.nextSeq
	p.dirty = false
	store, seq := v.env.store, v.nextSeq
	return func() tea.Msg {
		e, err := store.Entries(id, liveTail)
		return liveEntriesMsg{id: id, seq: seq, entries: e, err: err}
	}
}

// Assignment.

// assign brings the assignment up to date with the sessions and the panes
// wanted, then works out which panes the window shows. It starts no loads,
// so SetSize can call it; reassign does both.
func (v *liveView) assign() {
	byID := make(map[string]*core.Session, len(v.env.sessions))
	for i := range v.env.sessions {
		byID[v.env.sessions[i].ID] = &v.env.sessions[i]
	}
	want := v.wantPanes()
	v.assigned = slices.DeleteFunc(v.assigned, func(id string) bool { return byID[id] == nil })
	v.trim(want)
	fit := v.fit(want)
	for _, s := range v.unassigned() {
		if !v.place(s.ID, fit, byID) {
			break
		}
	}

	v.slots = v.slots[:0]
	for _, i := range v.shown(fit) {
		v.slots = append(v.slots, v.assigned[i])
	}
	v.forgetUnassigned()
	f := slices.Index(v.slots, v.focusID)
	if f < 0 {
		f = min(v.focus, len(v.slots)-1)
	}
	v.focus, v.focusID = max(f, 0), ""
	if len(v.slots) > 0 {
		v.focusID = v.slots[v.focus]
	} else {
		v.zoom = false
	}
}

// trim cuts the assignment to n panes, keeping the focused and pinned sessions.
func (v *liveView) trim(n int) {
	if len(v.assigned) <= n {
		return
	}
	if n <= 0 {
		v.assigned = v.assigned[:0]
		return
	}
	if f := slices.Index(v.assigned, v.focusID); f >= n {
		v.assigned[n-1], v.assigned[f] = v.assigned[f], v.assigned[n-1]
	}
	// Keep pinned sessions within the kept prefix where possible.
	for i := n; i < len(v.assigned); i++ {
		if !v.pinned[v.assigned[i]] {
			continue
		}
		for j := n - 1; j >= 0; j-- {
			id := v.assigned[j]
			if id != v.focusID && !v.pinned[id] {
				v.assigned[j], v.assigned[i] = v.assigned[i], v.assigned[j]
				break
			}
		}
	}
	v.assigned = v.assigned[:n]
}

func (v *liveView) swapFocused(dir int) tea.Cmd {
	n := len(v.slots)
	if n < 2 {
		return nil
	}
	other := v.focus + dir
	if other < 0 || other >= n {
		return nil
	}
	aID, bID := v.slots[v.focus], v.slots[other]
	v.slots[v.focus], v.slots[other] = bID, aID
	ia := slices.Index(v.assigned, aID)
	ib := slices.Index(v.assigned, bID)
	if ia >= 0 && ib >= 0 {
		v.assigned[ia], v.assigned[ib] = v.assigned[ib], v.assigned[ia]
	}
	v.setFocus(other)
	return nil
}

// shown is which panes of the assignment are on screen when n fit: the
// first n, with the focused one in the last place when it would be off.
func (v *liveView) shown(n int) []int {
	n = min(n, len(v.assigned))
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	if f := slices.Index(v.assigned, v.focusID); f >= n && n > 0 {
		out[n-1] = f
	}
	return out
}

// place gives a live session a pane: a new one on screen, else an ended
// session's pane on screen, else a new one off screen, else an ended
// session's pane off screen. It reports false when there is none.
func (v *liveView) place(id string, fit int, byID map[string]*core.Session) bool {
	if len(v.assigned) < fit {
		v.assigned = append(v.assigned, id)
		return true
	}
	on := v.shown(fit)
	if i := v.endedPane(on, byID); i >= 0 {
		v.assigned[i] = id
		return true
	}
	if len(v.assigned) < v.wantPanes() {
		v.assigned = append(v.assigned, id)
		return true
	}
	var off []int
	for i := range v.assigned {
		if !slices.Contains(on, i) {
			off = append(off, i)
		}
	}
	if i := v.endedPane(off, byID); i >= 0 {
		v.assigned[i] = id
		return true
	}
	return false
}

// endedPane is the pane among panes whose session ended longest ago, never
// the focused or a pinned one, or -1.
func (v *liveView) endedPane(panes []int, byID map[string]*core.Session) int {
	best := -1
	for _, i := range panes {
		s := byID[v.assigned[i]]
		if s.ID == v.focusID || s.Live != nil || v.pinned[s.ID] {
			continue
		}
		if best < 0 || s.LastActivity.Before(byID[v.assigned[best]].LastActivity) {
			best = i
		}
	}
	return best
}

// reassign assigns panes and loads the ones that need it.
func (v *liveView) reassign() tea.Cmd {
	v.assign()
	return v.loadMissing()
}

// loadMissing loads every pane that has no entries and no load under way,
// once the view is on screen.
func (v *liveView) loadMissing() tea.Cmd {
	if !v.visible {
		return nil
	}
	var cmds []tea.Cmd
	for _, id := range v.slots {
		p := v.panes[id]
		if id != "" && (p == nil || (!p.loaded && p.seq == 0)) {
			cmds = append(cmds, v.load(id))
		}
	}
	return tea.Batch(cmds...)
}

// unassigned lists live sessions without a pane in the assignment:
// waiting first, then most recently active first.
func (v *liveView) unassigned() []core.Session { return v.liveExcept(v.assigned) }

// offscreen lists live sessions with no pane on screen, in the same order.
func (v *liveView) offscreen() []core.Session { return v.liveExcept(v.slots) }

func (v *liveView) liveExcept(ids []string) []core.Session {
	var waiting, rest []core.Session
	for _, s := range v.env.sessions {
		if s.Live == nil || slices.Contains(ids, s.ID) {
			continue
		}
		if s.Status() == core.StatusWaiting {
			waiting = append(waiting, s)
		} else {
			rest = append(rest, s)
		}
	}
	return append(waiting, rest...)
}

func (v *liveView) forgetUnassigned() {
	maps.DeleteFunc(v.panes, func(id string, _ *livePane) bool {
		return !slices.Contains(v.assigned, id)
	})
}

// Layout.

// gridShape is how n panes are arranged: rows of cols, the last row possibly
// shorter.
type gridShape struct{ cols, rows int }

func (v *liveView) gridH() int { return max(v.h-stripRows, 0) }

// arrange picks the arrangement of n panes that keeps panes closest to
// square on screen (a cell is about twice as tall as it is wide), and
// reports false when n panes of the minimum size do not fit.
func arrange(n, w, h int) (gridShape, bool) {
	best, bestScore := gridShape{}, -1
	for c := 1; c <= n; c++ {
		r := (n + c - 1) / c
		pw, ph := w/c, h/r
		if pw < minPaneW || ph < minPaneH {
			continue
		}
		if score := min(pw*10/22, ph); score > bestScore {
			best, bestScore = gridShape{c, r}, score
		}
	}
	return best, bestScore >= 0
}

// fit is how many of want panes fit, at least one.
func (v *liveView) fit(want int) int {
	if want <= 1 {
		return 1
	}
	gh := v.gridH()
	switch v.env.layout.LiveLayout {
	case "columns":
		return min(want, max(v.w/28, 1))
	case "rows":
		return min(want, max(gh/6, 1))
	case "main-side":
		if v.w < 52 {
			return 1
		}
		return min(want, 1+max(gh/6, 1))
	}
	for n := want; n > 1; n-- {
		if _, ok := arrange(n, v.w, gh); ok {
			return n
		}
	}
	return 1
}

// rect is a pane's place in the view.
type rect struct{ x, y, w, h int }

// rects places the panes, or the focused pane alone when zoomed.
func (v *liveView) rects() []rect {
	n := len(v.slots)
	if n == 0 {
		return nil
	}
	gh := v.gridH()
	if v.zoom {
		out := make([]rect, n)
		out[v.focus] = rect{0, 0, v.w, gh}
		return out
	}
	switch v.env.layout.LiveLayout {
	case "columns":
		out := make([]rect, n)
		for i := range n {
			x0, x1 := v.w*i/n, v.w*(i+1)/n
			out[i] = rect{x0, 0, x1 - x0, gh}
		}
		return out
	case "rows":
		out := make([]rect, n)
		for i := range n {
			y0, y1 := gh*i/n, gh*(i+1)/n
			out[i] = rect{0, y0, v.w, y1 - y0}
		}
		return out
	case "main-side":
		if n == 1 {
			return []rect{{0, 0, v.w, gh}}
		}
		ratio := v.env.layout.PreviewRatio
		if ratio == 0 {
			ratio = defaultPreviewRatio
		}
		mainW := int(math.Round(float64(v.w) * ratio))
		if v.w >= 48 {
			mainW = min(max(mainW, 24), v.w-24)
		} else {
			mainW = v.w / 2
		}
		out := make([]rect, n)
		out[0] = rect{0, 0, mainW, gh}
		side := n - 1
		for i := range side {
			y0, y1 := gh*i/side, gh*(i+1)/side
			out[i+1] = rect{mainW, y0, v.w - mainW, y1 - y0}
		}
		return out
	}
	g, ok := arrange(n, v.w, gh)
	if !ok {
		g = gridShape{1, n}
	}
	out := make([]rect, 0, n)
	for r := range g.rows {
		inRow := min(g.cols, n-r*g.cols)
		y0, y1 := gh*r/g.rows, gh*(r+1)/g.rows
		for c := range inRow {
			x0, x1 := v.w*c/inRow, v.w*(c+1)/inRow
			out = append(out, rect{x0, y0, x1 - x0, y1 - y0})
		}
	}
	return out
}

// paneAt is the pane under a point, or -1.
func (v *liveView) paneAt(x, y int) int {
	for i, r := range v.rects() {
		if r.w > 0 && x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h {
			return i
		}
	}
	return -1
}

// paneBodyH and paneTextW are the conversation area of pane i: inside
// the border and margins, under the pane's header.
func (v *liveView) paneBodyH(i int) int {
	rs := v.rects()
	if i >= len(rs) {
		return 1
	}
	s, _ := v.env.session(v.slots[i])
	return max(rs[i].h-2-len(v.paneHead(s, rs[i].w-4)), 1)
}

func (v *liveView) paneTextW(i int) int {
	rs := v.rects()
	if i >= len(rs) {
		return 1
	}
	return max(rs[i].w-4, 1)
}

// Rendering.

func (v *liveView) View() string {
	if v.w <= 0 || v.h <= 0 {
		return ""
	}
	canvas := make([][]string, v.gridH()) // per line, the pane segments left to right
	for i, r := range v.rects() {
		if r.w == 0 {
			continue
		}
		for j, l := range v.pane(i, r.w, r.h) {
			canvas[r.y+j] = append(canvas[r.y+j], l)
		}
	}
	lines := make([]string, 0, v.h)
	for _, segs := range canvas {
		lines = append(lines, strings.Join(segs, ""))
	}
	if len(v.slots) == 0 && len(lines) > 0 {
		lines[len(lines)/2] = v.centred(v.env.st.muted.Render("No live sessions right now."))
		if j := len(lines)/2 + 1; j < len(lines) {
			lines[j] = v.centred(v.env.st.faint.Render("A pane opens for each claude or agy session as it starts."))
		}
	}
	lines = append(lines, v.strip())
	return clip(strings.Join(lines, "\n"), v.w, v.h)
}

// centred places s in the middle of a line of the view.
func (v *liveView) centred(s string) string {
	s = truncate(s, v.w)
	return strings.Repeat(" ", max((v.w-width(s))/2, 0)) + s
}

// pane renders pane i in exactly h lines of w cells.
func (v *liveView) pane(i, w, h int) []string {
	st := v.env.st
	g := st.glyphSet()
	s, ok := v.env.session(v.slots[i])
	p := v.panes[s.ID]
	focused := i == v.focus
	chrome := st.paneChrome("live_"+itoa(i+1), i, s, focused)
	b, bs := chrome.border, chrome.borderStyle
	if !ok {
		b = st.borderNormal
		if b.h == "" {
			b = borderRound
		}
		bs = st.faint
	}
	iw, ih := max(w-2, 0), max(h-2, 0)

	label := " " + itoa(i+1) + " "
	if focused {
		label = " ▶" + itoa(i+1) + " "
	}
	if ok && v.pinned[s.ID] {
		label += g.pin + " "
	}
	top := chrome.titleStyle.Render(label)
	if !ok {
		top = bs.Render(label)
	}
	if ok {
		top += v.paneBadge(s, chrome.badgeStyle) + " "
	}
	var bottom string
	if ok {
		if p != nil && p.back > 0 {
			bottom = st.accent.Render(" ↑" + itoa(p.back) + " paused · " + keyLabel(v.env.keys.Bottom, 1) + " to follow ")
		} else if s.Live != nil {
			if name := oneLine(s.Live.Name); name != "" {
				bottom = st.muted.Render(" " + name + " ")
			}
		}
	}

	var body []string
	if !ok {
		body = []string{"", st.muted.Render(truncate("No live session for this pane.", iw-1))}
	} else {
		head := v.paneHead(s, iw-2)
		n := max(ih-len(head), 0)
		var entries []core.Entry
		var loadErr error
		var back int
		var loaded bool
		if p != nil {
			entries, loadErr, back, loaded = p.entries, p.loadErr, p.back, p.loaded
		}
		convo := convoTail(st, entries, loadErr, iw-2, n+back)
		if !loaded && loadErr == nil {
			convo = []string{st.muted.Render("Loading…")}
		}
		if len(convo) > n {
			convo = convo[:n]
		}
		body = append(head, convo...)
	}

	out := make([]string, 0, h)
	out = append(out, bs.Render(b.tl+b.h)+edge(top, b.h, bs, iw-1)+bs.Render(b.tr))
	for j := range ih {
		l := ""
		if j < len(body) {
			l = body[j]
		}
		out = append(out, bs.Render(b.v)+" "+fit(l, iw-1)+bs.Render(b.v))
	}
	if h >= 2 {
		out = append(out, bs.Render(b.bl)+edgeRight(bottom, b.h, bs, iw)+bs.Render(b.br))
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	return out[:h]
}

// edge is a border run w cells wide starting with label.
func edge(label, h string, bs lipgloss.Style, w int) string {
	label = truncate(label, w)
	return label + bs.Render(strings.Repeat(h, max(w-width(label), 0)))
}

// edgeRight is a border run w cells wide ending with label and one rule.
func edgeRight(label, h string, bs lipgloss.Style, w int) string {
	label = truncate(label, max(w-1, 0))
	return bs.Render(strings.Repeat(h, max(w-width(label)-1, 0))) + label + bs.Render(strings.Repeat(h, min(1, w)))
}

// paneBadge is the status for a pane's top edge. Waiting is shown in
// reverse video with the word in capitals, so it stands out without
// colour.
func (v *liveView) paneBadge(s core.Session, badgeStyle lipgloss.Style) string {
	st := v.env.st
	g := st.glyphSet()
	now := v.env.now()
	switch s.Status() {
	case core.StatusWaiting:
		return st.statusStyle(core.StatusWaiting).Reverse(true).Render(" "+g.waiting+" WAITING ") +
			st.statusStyle(core.StatusWaiting).Render(" "+since(now, s.Live.StatusSince))
	case core.StatusEnded:
		return st.badge(core.StatusEnded) + st.muted.Render(" "+ago(now, s.LastActivity))
	}
	return badgeStyle.Render(g.status(s.Status())+" "+statusWord(s.Status())) + st.muted.Render(" "+since(now, s.Live.StatusSince))
}

// paneHead is the title, the facts line and, for a waiting session, what
// it waits for.
func (v *liveView) paneHead(s core.Session, w int) []string {
	st := v.env.st
	if s.ID == "" {
		return nil
	}
	sep := st.faint.Render(" · ")
	facts := st.text.Render(oneLine(projectName(s.ProjectDir)))
	if s.Model != "" {
		facts += sep + st.muted.Render(oneLine(shortModel(s.Model)))
	}
	facts += sep + st.gaugeInline(s) + sep + st.muted.Render(fmtCost(s.CostKind, s.CostUSD))
	head := []string{st.bold.Render(truncate(oneLine(s.Title), w)), truncate(facts, w)}
	if s.Live != nil && s.Live.Resources != nil && w >= 24 {
		r := s.Live.Resources
		g := st.glyphSet()
		res := st.muted.Render(g.cpu+" ") + st.text.Render(strings.TrimSpace(formatCPU(r.CPUPercent))) +
			sep + st.muted.Render(g.ram+" ") + st.text.Render(strings.TrimSpace(formatBytesMB(r.RSSBytes)))
		if burn := s.BurnRate(v.env.now(), 5*time.Minute); burn > 0 {
			res += sep + st.text.Render(strings.TrimSpace(formatBurnRate(burn)))
		}
		head = append(head, truncate(res, w))
	}
	if s.Status() == core.StatusWaiting {
		what := oneLine(s.Live.WaitingFor)
		if what == "" {
			what = "your input"
		}
		head = append(head, st.statusStyle(core.StatusWaiting).Render(truncate("▶ needs you: "+what, w)))
	}
	return append(head, st.faint.Render(strings.Repeat(st.glyphSet().rule, max(w, 0))))
}

// strip is the line under the grid: the pane count and the live sessions
// that have no pane, waiting ones first and loud.
func (v *liveView) strip() string {
	st := v.env.st
	live := 0
	for _, s := range v.env.sessions {
		if s.Live != nil {
			live++
		}
	}
	left := " " + st.muted.Render(itoa(len(v.slots))+plural(len(v.slots), " pane", " panes")+" · "+itoa(live)+" live")
	if v.zoom {
		left += st.muted.Render(" · zoomed")
	}
	if live == 0 {
		return left + st.muted.Render(" · live sessions appear here when claude or agy runs")
	}
	off := v.offscreen()
	if len(off) == 0 {
		return left
	}
	g := st.glyphSet()
	parts := []string{st.muted.Render(itoa(len(off)) + " without a pane:")}
	for _, s := range off {
		if s.Status() == core.StatusWaiting {
			parts = append(parts, st.statusStyle(core.StatusWaiting).Reverse(true).Render(" "+g.waiting+" WAITING ")+" "+
				st.statusStyle(core.StatusWaiting).Render(truncate(oneLine(s.Title), 32)))
		} else {
			parts = append(parts, st.mark(s.Status())+" "+st.text.Render(truncate(oneLine(s.Title), 24)))
		}
	}
	more := st.muted.Render("  " + keyLabel(v.env.keys.MorePanes, 1) + " adds a pane")
	line := left + st.muted.Render(" · ") + strings.Join(parts, "  ")
	if width(line)+width(more) <= v.w {
		line += more
	}
	return line
}
