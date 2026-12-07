package tui

import (
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/DanielTso/ccdeck/internal/core"
)

const maxOpenTabs = 6

type tabKind uint8

const (
	tabTranscript tabKind = iota
	tabMarkdown
)

type openTab struct {
	kind       tabKind
	key        string
	title      string
	transcript *transcriptView
	doc        *docTabView
}

func (t *openTab) view() view {
	if t.kind == tabMarkdown {
		return t.doc
	}
	return t.transcript
}

type headerHit struct {
	x0, x1   int
	view     viewID
	tabIdx   int
	closeTab bool
}

func (m *Model) handleHeaderClick(x int) tea.Cmd {
	// Ensure headerHits is populated even if clicked before first View().
	if len(m.headerHits) == 0 && m.width > 0 {
		_ = m.header()
	}
	for _, hit := range m.headerHits {
		if x >= hit.x0 && x < hit.x1 {
			if hit.closeTab {
				return m.closeTab(hit.tabIdx)
			}
			if hit.tabIdx >= 0 {
				return m.activateTab(hit.tabIdx)
			}
			return m.switchTo(hit.view)
		}
	}
	return nil
}

func (m *Model) cycleTab(dir int) tea.Cmd {
	total := 3 + len(m.openTabs)
	cur := int(m.active)
	if m.active == viewTranscript {
		if m.activeTab >= 0 {
			cur = 3 + m.activeTab
		} else {
			cur = 0
		}
	}
	next := (cur + dir + total) % total
	if next < 3 {
		return m.switchTo(viewID(next))
	}
	return m.activateTab(next - 3)
}

func (m *Model) openSessionTab(id, title string) tea.Cmd {
	if id == "" {
		return nil
	}
	for i, tab := range m.openTabs {
		if tab.kind == tabTranscript && tab.key == id {
			if title != "" {
				tab.title = title
				tab.transcript.titleOverride = title
			}
			cmd := tab.transcript.open(id)
			return tea.Batch(cmd, m.activateTab(i))
		}
	}
	tv := newTranscriptView(m.env)
	tv.titleOverride = title
	_ = tv.SetSize(m.width, m.bodyHeight())
	tabTitle := title
	if tabTitle == "" {
		if s, ok := m.env.session(id); ok && s.Title != "" {
			tabTitle = s.Title
		} else {
			tabTitle = "Transcript"
		}
	}
	tab := &openTab{
		kind:       tabTranscript,
		key:        id,
		title:      tabTitle,
		transcript: tv,
	}
	evictCmd := m.appendOpenTab(tab)
	idx := len(m.openTabs) - 1
	cmd := tv.open(id)
	return tea.Batch(evictCmd, cmd, m.activateTab(idx))
}

func (m *Model) openDocTab(path, title, content string) tea.Cmd {
	clean := filepath.Clean(path)
	if title == "" {
		title = filepath.Base(clean)
	}
	for i, tab := range m.openTabs {
		if tab.kind == tabMarkdown && tab.key == clean {
			tab.title = title
			tab.doc.setContent(title, content)
			return m.activateTab(i)
		}
	}
	dt := newDocTabView(m.env, clean, title, content)
	_ = dt.SetSize(m.width, m.bodyHeight())
	tab := &openTab{
		kind:  tabMarkdown,
		key:   clean,
		title: title,
		doc:   dt,
	}
	evictCmd := m.appendOpenTab(tab)
	return tea.Batch(evictCmd, m.activateTab(len(m.openTabs)-1))
}

func (m *Model) appendOpenTab(tab *openTab) tea.Cmd {
	var cmd tea.Cmd
	if len(m.openTabs) >= maxOpenTabs {
		evict := 0
		if m.activeTab == 0 && len(m.openTabs) > 1 {
			evict = 1
		}
		evicted := m.openTabs[evict]
		if sh, ok := evicted.view().(shower); ok {
			cmd = sh.Show(false)
		}
		m.openTabs = slices.Delete(m.openTabs, evict, evict+1)
		if m.activeTab > evict {
			m.activeTab--
		} else if m.activeTab == evict {
			m.activeTab = -1
		}
		m.syncTranscriptSlot()
	}
	m.openTabs = append(m.openTabs, tab)
	m.headerHits = nil
	return cmd
}

func (m *Model) syncTranscriptSlot() {
	if m.activeTab >= 0 && m.activeTab < len(m.openTabs) {
		if tv := m.openTabs[m.activeTab].transcript; tv != nil {
			m.views[viewTranscript] = tv
			return
		}
	}
	m.views[viewTranscript] = m.defaultTranscript
}

func (m *Model) activateTab(idx int) tea.Cmd {
	if idx < 0 || idx >= len(m.openTabs) {
		return nil
	}
	var cmds []tea.Cmd
	if m.active == viewTranscript {
		if m.activeTab == idx {
			return nil
		}
		if cur := m.activeView(); cur != nil {
			if sh, ok := cur.(shower); ok {
				cmds = append(cmds, sh.Show(false))
			}
		}
	} else {
		m.prev = m.active
		if sh, ok := m.views[m.active].(shower); ok {
			cmds = append(cmds, sh.Show(false))
		}
	}
	m.active = viewTranscript
	m.activeTab = idx
	m.headerHits = nil
	m.syncTranscriptSlot()
	if sh, ok := m.openTabs[idx].view().(shower); ok {
		cmds = append(cmds, sh.Show(true))
	}
	return tea.Batch(cmds...)
}

func (m *Model) closeTab(idx int) tea.Cmd {
	if idx < 0 || idx >= len(m.openTabs) {
		return nil
	}
	wasActive := m.active == viewTranscript && m.activeTab == idx
	var cmds []tea.Cmd
	if sh, ok := m.openTabs[idx].view().(shower); ok {
		cmds = append(cmds, sh.Show(false))
	}
	m.openTabs = slices.Delete(m.openTabs, idx, idx+1)
	m.headerHits = nil
	if len(m.openTabs) == 0 {
		m.activeTab = -1
		m.syncTranscriptSlot()
		if wasActive {
			target := m.prev
			if target == viewTranscript {
				target = viewSessions
			}
			m.active = target
			if sh, ok := m.views[target].(shower); ok {
				cmds = append(cmds, sh.Show(true))
			}
		}
		return tea.Batch(cmds...)
	}
	if wasActive {
		m.activeTab = min(idx, len(m.openTabs)-1)
		m.syncTranscriptSlot()
		if sh, ok := m.openTabs[m.activeTab].view().(shower); ok {
			cmds = append(cmds, sh.Show(true))
		}
		return tea.Batch(cmds...)
	}
	if m.activeTab > idx {
		m.activeTab--
	} else if m.activeTab == idx {
		m.activeTab = min(idx, len(m.openTabs)-1)
	}
	m.syncTranscriptSlot()
	return tea.Batch(cmds...)
}

// header is the tab bar on the left and live counts on the right.
func (m *Model) header() string {
	st := m.env.st
	k := m.env.keys
	g := st.glyphSet()
	m.headerHits = m.headerHits[:0]

	pad := " "
	if st.typo.Density == "comfortable" && m.width >= 60 {
		pad = "  "
	}

	renderTabLabel := func(num, label string, active bool) string {
		style := st.tab
		if active {
			style = st.tabActive
		}
		if st.typo.TabStyle == "bracket" && active {
			return st.muted.Render(num) + " " + style.Render("["+label+"]")
		}
		return st.muted.Render(num) + " " + style.Render(label)
	}

	left := pad + st.brand.Render("ccdeck") + "  "
	tabs := []struct {
		id viewID
		b  key.Binding
	}{{viewSessions, k.Sessions}, {viewLive, k.Live}, {viewUsage, k.Usage}}
	for _, t := range tabs {
		x0 := width(left)
		seg := renderTabLabel(keyLabel(t.b, 1), viewTitles[t.id], t.id == m.active)
		left += seg
		x1 := width(left)
		m.headerHits = append(m.headerHits, headerHit{x0: x0, x1: x1, view: t.id, tabIdx: -1})
		left += "  "
	}

	// Render open tabs into the space left before the compact right summary
	// (including the rate-limit badge without reset time when present).
	minRight := m.counts(true) + pad
	if badge := m.limitBadge(false); badge != "" {
		minRight = badge + st.faint.Render("  ") + minRight
	}

	if len(m.openTabs) > 0 {
		avail := m.width - width(left) - width(minRight) - 1
		left = m.appendOpenTabs(left, avail, renderTabLabel)
	} else if m.active == viewTranscript {
		left += st.faint.Render(g.prompt) + " " + st.tabActive.Render(viewTitles[viewTranscript])
	}

	// The right side gives way step by step: the counts lose their words,
	// the rate-limit badge its reset time and then the room around it, then
	// the badge goes, then the counts. The counts keep the right edge, and
	// at least a space separates the sides.
	right := ""
	for _, spec := range []struct {
		showBadge, reset, compact bool
		sep                       string
	}{
		{true, true, false, "  "},
		{true, true, true, "  "},
		{true, false, true, "  "},
		{true, false, true, " "},
		{false, false, true, ""},
	} {
		right = m.counts(spec.compact) + pad
		if spec.showBadge {
			if badge := m.limitBadge(spec.reset); badge != "" {
				right = badge + st.faint.Render(spec.sep) + right
			}
		}
		if width(left)+1+width(right) <= m.width {
			break
		}
		right = ""
	}
	gap := max(0, m.width-width(left)-width(right))
	return truncate(left+strings.Repeat(" ", gap)+right, m.width)
}

// counts summarises live sessions: waiting first, because it needs you.
// Compact drops the words and keeps the glyphs.
func (m *Model) counts(compact bool) string {
	st := m.env.st
	n := map[core.Status]int{}
	for _, s := range m.env.sessions {
		n[s.Status()]++
	}
	var parts []string
	for _, s := range []core.Status{core.StatusWaiting, core.StatusBusy, core.StatusIdle, core.StatusUnknown} {
		switch {
		case n[s] == 0:
		case compact:
			parts = append(parts, st.statusStyle(s).Render(st.statusGlyph(s)+itoa(n[s])))
		default:
			parts = append(parts, st.statusStyle(s).Render(st.statusGlyph(s)+" "+itoa(n[s])+" "+statusWord(s)))
		}
	}
	total := itoa(len(m.env.sessions))
	if !compact {
		total += " sessions"
	}
	parts = append(parts, st.muted.Render(total))
	return strings.Join(parts, st.faint.Render("  "))
}

func (m *Model) appendOpenTabs(left string, avail int, renderTabLabel func(num, label string, active bool) string) string {
	if avail < 8 {
		return left
	}
	st := m.env.st
	g := st.glyphSet()
	tabAvail := avail - 2
	titleMax := max(min(18, (tabAvail/len(m.openTabs))-6), 4)

	type renderedTab struct {
		bodySeg  string
		closeSeg string
		titleW   int
		w        int
	}
	buildTab := func(i, maxTitle int) renderedTab {
		tab := m.openTabs[i]
		short := truncate(oneLine(tab.title), maxTitle)
		active := m.active == viewTranscript && m.activeTab == i
		bodySeg := renderTabLabel(itoa(4+i), short, active)
		closeSeg := " " + st.muted.Render(g.closeTab)
		return renderedTab{
			bodySeg:  bodySeg,
			closeSeg: closeSeg,
			titleW:   width(short),
			w:        width(bodySeg) + width(closeSeg),
		}
	}

	tabs := make([]renderedTab, len(m.openTabs))
	for i := range m.openTabs {
		tabs[i] = buildTab(i, titleMax)
	}
	anchor := 0
	if m.activeTab >= 0 && m.activeTab < len(tabs) {
		anchor = m.activeTab
	}
	if tabs[anchor].w > tabAvail {
		overhead := tabs[anchor].w - tabs[anchor].titleW
		if fitTitle := tabAvail - overhead; fitTitle >= 1 {
			tabs[anchor] = buildTab(anchor, fitTitle)
		}
	}
	if tabs[anchor].w > tabAvail {
		return left
	}

	lo, hi := anchor, anchor
	used := tabs[anchor].w
	for {
		expanded := false
		if hi+1 < len(tabs) && used+2+tabs[hi+1].w <= tabAvail {
			hi++
			used += 2 + tabs[hi].w
			expanded = true
		}
		if lo-1 >= 0 && used+2+tabs[lo-1].w <= tabAvail {
			lo--
			used += 2 + tabs[lo].w
			expanded = true
		}
		if !expanded {
			break
		}
	}

	left += st.faint.Render(g.gutter) + " "
	for i := lo; i <= hi; i++ {
		if i > lo {
			left += "  "
		}
		x0 := width(left)
		left += tabs[i].bodySeg
		closeX0 := width(left)
		left += tabs[i].closeSeg
		x1 := width(left)
		m.headerHits = append(m.headerHits,
			headerHit{x0: x0, x1: closeX0, view: viewTranscript, tabIdx: i},
			headerHit{x0: closeX0, x1: x1, view: viewTranscript, tabIdx: i, closeTab: true},
		)
	}
	return left
}
