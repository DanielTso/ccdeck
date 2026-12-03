package tui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DanielTso/ccdeck/internal/core"
)

func TestMultiTabNonDestructiveOpenSwitchClose(t *testing.T) {
	h := newHarness(t, 140, 35)

	// Open session A and scroll/expand inside it.
	sA := h.selectTitle("memory growth")
	h.keys("o")
	if h.m.active != viewTranscript || len(h.m.openTabs) != 1 || h.m.activeTab != 0 {
		t.Fatalf("after opening A: active=%v openTabs=%d activeTab=%d", h.m.active, len(h.m.openTabs), h.m.activeTab)
	}
	tvA := h.transcript()
	h.keys("home")
	savedOffset := tvA.offset
	if tvA.follow {
		t.Fatal("home in A should stop following")
	}

	// Return to Sessions and open session B: A must remain untouched in tab 0.
	h.keys("esc")
	sB := h.selectTitle("rate limiter")
	h.keys("o")
	if len(h.m.openTabs) != 2 || h.m.activeTab != 1 {
		t.Fatalf("after opening B: openTabs=%d activeTab=%d", len(h.m.openTabs), h.m.activeTab)
	}
	tvB := h.transcript()
	if tvB.id != sB.ID || tvA.id != sA.ID || tvA == tvB {
		t.Fatalf("session B clobbered session A tab: tvA=%p(%s) tvB=%p(%s)", tvA, tvA.id, tvB, tvB.id)
	}

	// Switch back to tab 0 via shortcut "4": scroll position of A is preserved.
	h.keys("4")
	if h.m.activeTab != 0 || h.transcript() != tvA || tvA.offset != savedOffset {
		t.Fatalf("4 did not restore A with preserved scroll: tab=%d offset=%d want %d", h.m.activeTab, tvA.offset, savedOffset)
	}

	// Switch via ] and [ across tabs.
	h.keys("]")
	if h.m.activeTab != 1 || h.transcript() != tvB {
		t.Fatalf("] did not move to tab 1: activeTab=%d", h.m.activeTab)
	}
	h.keys("[")
	if h.m.activeTab != 0 || h.transcript() != tvA {
		t.Fatalf("[ did not move back to tab 0: activeTab=%d", h.m.activeTab)
	}

	// Reopening B from Sessions switches to existing tab 1 rather than duplicating.
	h.keys("1")
	h.selectTitle("rate limiter")
	h.keys("o")
	if len(h.m.openTabs) != 2 || h.m.activeTab != 1 {
		t.Fatalf("reopening B created duplicate tab: len=%d activeTab=%d", len(h.m.openTabs), h.m.activeTab)
	}

	// Close active tab with X and ctrl+w.
	h.keys("X")
	if len(h.m.openTabs) != 1 || h.m.activeTab != 0 || h.m.active != viewTranscript {
		t.Fatalf("after closing B: len=%d activeTab=%d active=%v", len(h.m.openTabs), h.m.activeTab, h.m.active)
	}
	h.send(tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
	if len(h.m.openTabs) != 0 || h.m.activeTab != -1 || h.m.active != viewSessions {
		t.Fatalf("after closing last tab: len=%d activeTab=%d active=%v", len(h.m.openTabs), h.m.activeTab, h.m.active)
	}
}

func TestOpenTabsCapEvictsCleanly(t *testing.T) {
	f := bigStore(10, 5)
	h := newHarnessOn(t, f, 160, 40)
	for i := range 8 {
		h.keys("1")
		h.selectTitle(f.sessions[i].Title)
		h.keys("o")
	}
	if len(h.m.openTabs) != maxOpenTabs {
		t.Fatalf("openTabs = %d, want cap %d", len(h.m.openTabs), maxOpenTabs)
	}
}

func TestHeaderTabClicksAndCloseGlyph(t *testing.T) {
	h := newHarness(t, 160, 35)
	h.selectTitle("rate limiter")
	h.keys("o")
	h.keys("1")
	h.selectTitle("memory growth")
	h.keys("o")

	// Render header so headerHits is populated.
	_ = h.view()
	if len(h.m.headerHits) < 5 {
		t.Fatalf("headerHits = %+v", h.m.headerHits)
	}

	// Click "2 Live" in header.
	var liveHit, tab0Hit, close0Hit headerHit
	for _, hit := range h.m.headerHits {
		if hit.tabIdx == -1 && hit.view == viewLive {
			liveHit = hit
		}
		if hit.tabIdx == 0 && !hit.closeTab {
			tab0Hit = hit
		}
		if hit.tabIdx == 0 && hit.closeTab {
			close0Hit = hit
		}
	}
	h.send(tea.MouseClickMsg{X: liveHit.x0, Y: 0, Button: tea.MouseLeft})
	if h.m.active != viewLive {
		t.Fatalf("clicking Live tab gave active=%v", h.m.active)
	}
	h.send(tea.MouseClickMsg{X: tab0Hit.x0, Y: 0, Button: tea.MouseLeft})
	if h.m.active != viewTranscript || h.m.activeTab != 0 {
		t.Fatalf("clicking open tab 0 gave active=%v tab=%d", h.m.active, h.m.activeTab)
	}
	h.send(tea.MouseClickMsg{X: close0Hit.x0, Y: 0, Button: tea.MouseLeft})
	if len(h.m.openTabs) != 1 {
		t.Fatalf("clicking × did not close tab: len=%d", len(h.m.openTabs))
	}
}

func TestDoubleClickOpensTabInSessionsAndLive(t *testing.T) {
	now := testNow
	h := newHarness(t, 120, 35, func(o *Options) {
		o.Now = func() time.Time { return now }
	})

	// Single click row 2 selects it without opening a tab.
	h.send(tea.MouseClickMsg{X: 5, Y: 2 + 2, Button: tea.MouseLeft})
	if h.m.active != viewSessions || len(h.m.openTabs) != 0 {
		t.Fatalf("single click opened tab: active=%v tabs=%d", h.m.active, len(h.m.openTabs))
	}
	// Clicking again after 500ms does NOT open a tab.
	now = now.Add(500 * time.Millisecond)
	h.send(tea.MouseClickMsg{X: 5, Y: 2 + 2, Button: tea.MouseLeft})
	if h.m.active != viewSessions {
		t.Fatal("slow second click should not open tab")
	}
	// Clicking again within 400ms opens the session in a tab.
	now = now.Add(200 * time.Millisecond)
	h.send(tea.MouseClickMsg{X: 5, Y: 2 + 2, Button: tea.MouseLeft})
	if h.m.active != viewTranscript || len(h.m.openTabs) != 1 {
		t.Fatalf("double click did not open tab: active=%v tabs=%d", h.m.active, len(h.m.openTabs))
	}

	// Double-click a pane in Live view opens its tab.
	h.keys("2")
	rs := h.live().rects()
	h.send(tea.MouseClickMsg{X: rs[1].x + 3, Y: rs[1].y + 2, Button: tea.MouseLeft})
	now = now.Add(150 * time.Millisecond)
	h.send(tea.MouseClickMsg{X: rs[1].x + 3, Y: rs[1].y + 2, Button: tea.MouseLeft})
	if h.m.active != viewTranscript || len(h.m.openTabs) != 2 {
		t.Fatalf("live double click did not open tab: active=%v tabs=%d", h.m.active, len(h.m.openTabs))
	}
}

func TestOpenSubagentAndMarkdownDocTabs(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "ARCHITECTURE.md")
	if err := os.WriteFile(docPath, []byte("# Architecture\n\n- Layer 1\n- Layer 2\n\n```go\nfunc ok() {}\n```\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	f := bigStore(2, 4)
	f.sessions[0].ProjectDir = dir
	f.sessions[0].Title = "Parent Session"
	f.sessions[0].Subagents = []core.Subagent{
		{ID: "sub-1", Type: "Researcher", Description: "scan codebase"},
		{ID: "sub-2", Type: "Reviewer", Description: "check diff"},
	}
	f.entries["sub-1"] = []core.Entry{{Kind: core.EntryText, Text: "Subagent 1 findings"}}
	f.entries["sub-2"] = []core.Entry{{Kind: core.EntryText, Text: "Subagent 2 findings"}}
	f.entries[f.sessions[0].ID] = append(f.entries[f.sessions[0].ID],
		core.Entry{Kind: core.EntryText, Text: "Updated ARCHITECTURE.md with details."})

	h := newHarnessOn(t, f, 140, 35)

	// Open subagent 1, then go back and press A again to open subagent 2.
	h.keys("A")
	if h.m.active != viewTranscript || h.transcript().id != "sub-1" {
		t.Fatalf("A did not open subagent 1: active=%v id=%q", h.m.active, h.transcript().id)
	}
	if !strings.Contains(h.view(), "Subagent 1 findings") || !strings.Contains(h.view(), "Researcher") {
		t.Fatalf("subagent 1 content/title missing:\n%s", h.view())
	}
	h.keys("1", "A")
	if h.transcript().id != "sub-2" || len(h.m.openTabs) != 2 {
		t.Fatalf("second A did not open subagent 2: id=%q tabs=%d", h.transcript().id, len(h.m.openTabs))
	}

	// Press M to open referenced ARCHITECTURE.md in a Markdown tab.
	h.keys("1", "M")
	if h.m.active != viewTranscript || len(h.m.openTabs) != 3 || h.m.openTabs[2].kind != tabMarkdown {
		t.Fatalf("M did not open markdown tab: active=%v tabs=%d", h.m.active, len(h.m.openTabs))
	}
	v := h.view()
	for _, want := range []string{"ARCHITECTURE.md", "Architecture", "• Layer 1", "│ func ok() {}"} {
		if !strings.Contains(v, want) {
			t.Errorf("markdown tab missing %q:\n%s", want, v)
		}
	}
	// Search inside the markdown tab.
	h.keys("/")
	h.typeText("Layer 2")
	h.keys("enter")
	if !strings.Contains(h.view(), "1/1 matches") {
		t.Errorf("markdown tab search failed:\n%s", h.view())
	}
	h.keys("T") // theme change re-renders doc tab without error
	if !strings.Contains(h.view(), "Layer 2") {
		t.Error("doc tab lost content after theme change")
	}
}

func TestSessionsPreviewToggleAndSplitResizeAndResources(t *testing.T) {
	h := newHarness(t, 120, 35)
	h.selectTitle("rate limiter")
	if !strings.Contains(h.view(), "resources") || !strings.Contains(h.view(), "CPU") {
		t.Errorf("sessions preview missing resources strip:\n%s", h.view())
	}
	beforePW := h.sessions().layout().prevW
	h.keys("}")
	if got := h.sessions().layout().prevW; got <= beforePW {
		t.Errorf("} did not widen preview: %d -> %d", beforePW, got)
	}
	h.keys("{", "{")
	if got := h.sessions().layout().prevW; got >= beforePW {
		t.Errorf("{ did not shrink preview: %d -> %d", beforePW, got)
	}
	h.keys("P")
	if h.sessions().layout().prevW != 0 {
		t.Error("P did not hide preview")
	}
	h.keys("P")
	if h.sessions().layout().prevW == 0 {
		t.Error("second P did not restore preview")
	}
}

func TestLiveLayoutsPinSwapAndResources(t *testing.T) {
	h := newHarness(t, 140, 40)
	h.keys("2")
	lv := h.live()

	// Resources strip appears inside live pane headers.
	if !strings.Contains(h.view(), "CPU") || !strings.Contains(h.view(), "M") {
		t.Errorf("live pane missing resource strip:\n%s", h.view())
	}

	// Cycle through all 5 LiveLayout modes and verify full coverage without overlap.
	for _, want := range []string{"grid", "columns", "rows", "main-side", "auto"} {
		h.keys("L")
		if h.m.env.layout.LiveLayout != want {
			t.Fatalf("L gave layout %q, want %q", h.m.env.layout.LiveLayout, want)
		}
		covered := map[[2]int]int{}
		for _, r := range lv.rects() {
			for y := r.y; y < r.y+r.h; y++ {
				for x := r.x; x < r.x+r.w; x++ {
					covered[[2]int{x, y}]++
				}
			}
		}
		if len(covered) != lv.w*lv.gridH() {
			t.Fatalf("layout %s: covered %d of %d", want, len(covered), lv.w*lv.gridH())
		}
		for c, n := range covered {
			if n != 1 {
				t.Fatalf("layout %s: cell %v covered %d times", want, c, n)
			}
		}
	}

	// Swap right (>) and swap left (<).
	firstID, secondID := lv.slots[0], lv.slots[1]
	h.keys(">")
	if lv.slots[0] != secondID || lv.slots[1] != firstID || lv.focus != 1 {
		t.Fatalf("> did not swap panes: slots=%v focus=%d", lv.slots, lv.focus)
	}
	h.keys("<")
	if lv.slots[0] != firstID || lv.slots[1] != secondID || lv.focus != 0 {
		t.Fatalf("< did not swap panes back: slots=%v focus=%d", lv.slots, lv.focus)
	}

	// Pinning an ended session prevents eviction when a new waiting session arrives.
	h.keys("m") // pin pane 0
	if !lv.pinned[firstID] {
		t.Fatal("m did not pin focused session")
	}
	h.keys("tab") // move focus away from pane 0
	h.setSessions(func(ss []core.Session) []core.Session {
		for i := range ss {
			if ss[i].ID == firstID {
				ss[i].Live = nil // ended, but pinned!
			}
		}
		fresh := ss[0]
		fresh.ID, fresh.Title = "newcomer", "Urgent newcomer"
		fresh.Live = &core.Live{PID: 99, Status: core.StatusWaiting, WaitingFor: "approve", StatusSince: testNow}
		return append([]core.Session{fresh}, ss...)
	})
	if !slices.Contains(lv.slots, firstID) {
		t.Fatalf("pinned ended session %q was evicted: slots=%v", firstID, lv.slots)
	}
}

func TestStatusLineBarToggleAndWidths(t *testing.T) {
	h := newHarness(t, 120, 35, func(o *Options) {
		o.StatusLine = StatusLine{ShowResources: true, ShowBurnRate: true}
	})
	if h.m.bodyHeight() != 33 {
		t.Fatalf("default bodyHeight = %d, want 33", h.m.bodyHeight())
	}
	h.keys("B")
	if !h.m.statusLine.Enabled || h.m.bodyHeight() != 32 {
		t.Fatalf("after B: enabled=%v bodyHeight=%d", h.m.statusLine.Enabled, h.m.bodyHeight())
	}
	v := h.view()
	if !strings.Contains(v, "5 live") || !strings.Contains(v, "CPU") || !strings.Contains(v, "RAM") || !strings.Contains(v, "ember · auto") {
		t.Errorf("status bar missing expected metrics:\n%s", v)
	}

	// ShowSelfMem renders heap metric and fits every width cleanly.
	h.m.statusLine.ShowSelfMem = true
	for _, sz := range [][2]int{{40, 10}, {60, 14}, {80, 24}, {120, 35}} {
		h.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		lines := strings.Split(h.view(), "\n")
		if len(lines) != sz[1] {
			t.Errorf("%dx%d with status bar: %d lines", sz[0], sz[1], len(lines))
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w > sz[0] {
				t.Errorf("%dx%d line %d width %d > %d: %q", sz[0], sz[1], i, w, sz[0], l)
			}
		}
	}
	h.keys("B")
	if h.m.statusLine.Enabled || h.m.bodyHeight() != 35-2 {
		t.Fatal("second B did not disable status bar")
	}
}

func TestSettingsOverlayLivePreviewAndSave(t *testing.T) {
	var saved []SavedSettings
	var saveErr error
	h := newHarness(t, 120, 35, func(o *Options) {
		o.SaveSettings = func(s SavedSettings) error {
			saved = append(saved, s)
			return saveErr
		}
	})

	h.keys(",")
	if !h.m.settings.open || !strings.Contains(h.view(), "Settings") || !strings.Contains(h.view(), "live preview") {
		t.Fatalf(", did not open settings overlay:\n%s", h.view())
	}

	// Row 0 is Theme: pressing right switches from ember -> tidepool live.
	h.send(tea.KeyPressMsg{Code: tea.KeyRight})
	if got := h.m.env.st.theme.name; got != "tidepool" {
		t.Fatalf("theme after right = %q, want tidepool", got)
	}

	// Row 1 is Pane Color Mode: down + right -> by-source.
	h.keys("j")
	h.send(tea.KeyPressMsg{Code: tea.KeyRight})
	if got := h.m.env.layout.PaneColorMode; got != "by-source" {
		t.Fatalf("PaneColorMode = %q, want by-source", got)
	}

	// Toggle Resource Status Bar (last row: up wraps to it) with enter.
	h.keys("home") // ignored in overlay
	h.keys("k", "k")
	h.send(tea.KeyPressMsg{Code: tea.KeyRight})
	if !h.m.statusLine.Enabled {
		t.Fatal("Resource Status Bar not toggled on")
	}

	// Save settings with 's'.
	h.keys("s")
	if len(saved) != 1 || saved[0].Theme != "tidepool" || saved[0].Layout.PaneColorMode != "by-source" || !saved[0].StatusLine.Enabled {
		t.Fatalf("saved = %+v", saved)
	}
	if !strings.Contains(h.view(), "Saved settings to config.toml") {
		t.Errorf("save confirmation missing:\n%s", h.view())
	}

	// Save error is reported cleanly.
	saveErr = errors.New("disk full")
	h.keys("s")
	if !strings.Contains(h.view(), "disk full") {
		t.Errorf("save error missing:\n%s", h.view())
	}

	h.keys("esc")
	if h.m.settings.open {
		t.Fatal("esc did not close settings overlay")
	}
}

func TestClipboardYank(t *testing.T) {
	f := bigStore(2, 3)
	f.sessions[0].Source = "claude"
	f.sessions[1].Source = "agy"
	h := newHarnessOn(t, f, 120, 35)

	// Yank Claude session.
	h.keys("y")
	if !strings.Contains(h.view(), "Copied: claude --resume "+f.sessions[0].ID) {
		t.Errorf("yank claude session status missing:\n%s", h.view())
	}

	// Yank Agy session.
	h.keys("down", "y")
	if !strings.Contains(h.view(), "Copied: agy --resume "+f.sessions[1].ID) {
		t.Errorf("yank agy session status missing:\n%s", h.view())
	}

	// Verify Update emits a non-nil clipboard command.
	_, cmd := h.m.Update(keyPress("y"))
	if cmd == nil {
		t.Fatal("y returned nil command")
	}

	// Yank inside transcript with focused foldable item.
	h.keys("home", "o", "tab", "y")
	if !strings.Contains(h.view(), "Copied:") {
		t.Errorf("yank in transcript missing confirmation:\n%s", h.view())
	}
}
