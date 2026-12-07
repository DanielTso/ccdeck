package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DanielTso/ccdeck/internal/core"
)

func TestShortAndNarrowTerminalPanics(t *testing.T) {
	t.Run("usage view short terminal and stale offset", func(t *testing.T) {
		f := bigStore(6, 2)
		h := newHarnessOn(t, f, 80, 24)
		h.keys("3")
		h.send(dailyMsg{})
		for range 5 {
			h.keys("down")
		}
		for _, height := range []int{1, 2, 3, 4, 5, 6} {
			h.send(tea.WindowSizeMsg{Width: 80, Height: height})
			_ = h.m.View()
		}
		f.sessions = f.sessions[:1]
		h.send(sessionsMsg{})
		_ = h.usage().View()
		_ = h.usage().sessionTable(-3)
	})

	t.Run("sessions view narrow tall terminal", func(t *testing.T) {
		h := newHarness(t, 80, 24)
		for _, sz := range [][2]int{{1, 20}, {2, 20}, {2, 25}, {3, 25}} {
			h.send(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			out := h.m.View().Content
			if lines := strings.Split(out, "\n"); len(lines) != sz[1] {
				t.Fatalf("%dx%d: got %d lines", sz[0], sz[1], len(lines))
			}
		}
	})

	t.Run("transcript view empty or stale starts when width <= 0", func(t *testing.T) {
		f := bigStore(2, 10)
		h := newHarnessOn(t, f, 0, 20)
		tv := newTranscriptView(h.m.env)
		tv.SetSize(0, 18)
		tv.id = "s-0000"
		tv.loaded = true
		tv.setEntries(makeEntries(0, 6))

		_ = tv.Update(keyPress("tab"))
		_ = tv.Update(keyPress("enter"))
		_ = tv.Update(keyPress("/"))
		_ = tv.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
		_ = tv.Update(keyPress("enter"))
		_ = tv.Update(keyPress("e"))
		_ = tv.Update(tea.MouseClickMsg{X: 2, Y: 2, Button: tea.MouseLeft})

		tv.SetSize(80, 18)
		tv.SetSize(0, 18)
		tv.setEntries(makeEntries(0, 12))
		tv.sel = len(tv.items) - 1
		_ = tv.Update(keyPress("enter"))
		_ = tv.Update(keyPress("tab"))
		_ = tv.Update(keyPress("e"))
		_ = tv.Update(keyPress("/"))
		_ = tv.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	})
}

func TestTinyTerminalScreenClip(t *testing.T) {
	h := newHarness(t, 80, 24)
	for _, statusOn := range []bool{false, true} {
		h.m.statusLine.Enabled = statusOn
		for _, height := range []int{1, 2, 3} {
			h.send(tea.WindowSizeMsg{Width: 40, Height: height})
			out := h.m.View().Content
			lines := strings.Split(out, "\n")
			if len(lines) != height {
				t.Fatalf("status=%v 40x%d: got %d lines, want %d", statusOn, height, len(lines), height)
			}
			for i, l := range lines {
				if w := ansi.StringWidth(l); w > 40 {
					t.Errorf("status=%v 40x%d line %d width %d > 40", statusOn, height, i, w)
				}
			}
		}
	}
	h.m.statusLine.Enabled = false
	h.send(tea.WindowSizeMsg{Width: 40, Height: 2})
	h.keys("?")
	if got := len(strings.Split(h.m.View().Content, "\n")); got != 2 {
		t.Fatalf("help overlay on 40x2: got %d lines", got)
	}
	h.keys("esc", ",")
	if got := len(strings.Split(h.m.View().Content, "\n")); got != 2 {
		t.Fatalf("settings overlay on 40x2: got %d lines", got)
	}
}

func TestSettingsAutoThemeLabelAndScrollClamp(t *testing.T) {
	var saved []SavedSettings
	h := newHarness(t, 80, 12, func(o *Options) {
		o.Theme = ""
		o.SaveSettings = func(s SavedSettings) error {
			saved = append(saved, s)
			return nil
		}
	})
	wantLabel := "auto (" + h.m.themes[h.m.themeIdx].name + ")"
	if got := h.m.settingsItems()[0].value; got != wantLabel {
		t.Fatalf("Theme value = %q, want %q", got, wantLabel)
	}

	h.keys(",")
	for range 12 {
		h.keys("down")
	}
	_ = h.view()
	if h.m.settings.scroll == 0 {
		t.Fatal("expected settings scroll > 0 on short terminal")
	}

	h.send(tea.WindowSizeMsg{Width: 80, Height: 35})
	box := ansi.Strip(h.m.settingsBox())
	if h.m.settings.scroll != 0 {
		t.Fatalf("settings scroll after resize = %d, want 0", h.m.settings.scroll)
	}
	if !strings.Contains(box, wantLabel) {
		t.Fatalf("settingsBox missing autoTheme label %q:\n%s", wantLabel, box)
	}

	h.keys("s")
	if len(saved) != 1 || saved[0].Theme != "" {
		t.Fatalf("saved = %+v, want Theme==\"\"", saved)
	}
}

func TestNarrowHeaderWindowsActiveTab(t *testing.T) {
	f := bigStore(maxOpenTabs, 2)
	for i := range f.sessions {
		f.sessions[i].Title = fmt.Sprintf("Tab%d", i)
	}
	h := newHarnessOn(t, f, 74, 24)
	for i := range maxOpenTabs {
		h.keys("1")
		h.selectTitle(f.sessions[i].Title)
		h.keys("o")
	}
	if h.m.activeTab != maxOpenTabs-1 {
		t.Fatalf("activeTab = %d, want %d", h.m.activeTab, maxOpenTabs-1)
	}
	hdr := ansi.Strip(h.m.header())
	if !strings.Contains(hdr, "9 Tab5") {
		t.Fatalf("narrow header missing active tab 5 (%q):\n%s", "9 Tab5", hdr)
	}
	if strings.Contains(hdr, "4 Tab0") {
		t.Fatalf("expected narrow header to drop earlier tab 0:\n%s", hdr)
	}
	var activeHit headerHit
	found := false
	for _, hit := range h.m.headerHits {
		if hit.tabIdx == maxOpenTabs-1 && !hit.closeTab {
			activeHit = hit
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("active tab %d missing from headerHits: %+v", maxOpenTabs-1, h.m.headerHits)
	}
	h.keys("1")
	_ = h.m.header()
	h.send(tea.MouseClickMsg{X: activeHit.x0, Y: 0, Button: tea.MouseLeft})
	if h.m.active != viewTranscript || h.m.activeTab != maxOpenTabs-1 {
		t.Fatalf("clicking windowed tab %d gave active=%v tab=%d", maxOpenTabs-1, h.m.active, h.m.activeTab)
	}

	h.keys("6")
	_ = h.m.header()
	var tab2Hit, tab2Close headerHit
	found = false
	for _, hit := range h.m.headerHits {
		if hit.tabIdx == 2 && !hit.closeTab {
			tab2Hit = hit
			found = true
		}
		if hit.tabIdx == 2 && hit.closeTab {
			tab2Close = hit
		}
	}
	if !found {
		t.Fatalf("active tab 2 missing from headerHits: %+v", h.m.headerHits)
	}
	h.keys("1")
	if h.m.active != viewSessions {
		t.Fatal("expected viewSessions")
	}
	_ = h.m.header()
	h.send(tea.MouseClickMsg{X: tab2Hit.x0, Y: 0, Button: tea.MouseLeft})
	if h.m.active != viewTranscript || h.m.activeTab != 2 {
		t.Fatalf("clicking windowed tab 2 gave active=%v tab=%d", h.m.active, h.m.activeTab)
	}
	before := len(h.m.openTabs)
	h.send(tea.MouseClickMsg{X: tab2Close.x0, Y: 0, Button: tea.MouseLeft})
	if len(h.m.openTabs) != before-1 {
		t.Fatalf("clicking close on windowed tab 2 did not close: %d -> %d", before, len(h.m.openTabs))
	}
}

func TestMetadataSanitizationOneLine(t *testing.T) {
	dirty := "evil\nline2\x1b[2J\x1b[99H"
	f := bigStore(2, 0)
	f.sessions[0].ProjectDir = "/tmp/proj\nbreak\x1b[2J"
	f.sessions[0].Model = "claude-opus-5-5\n\x1b[2J"
	f.sessions[0].GitBranch = "main\nbranch\x1b[99H"
	f.sessions[0].Version = "2.1\n\x1b[2J"
	f.sessions[0].Live.Name = "live\nname\x1b[2J"
	f.sessions[0].Subagents = []core.Subagent{{
		ID:           "sub-1",
		Type:         "Explore\n\x1b[2J",
		Description:  "desc",
		LastActivity: testNow,
	}}
	f.entries["s-0000"] = []core.Entry{
		{Kind: core.EntryToolUse, Tool: "Read\nEvil\x1b[2J", Text: "a.go", ToolID: "t1"},
		{Kind: core.EntryToolResult, Text: "ok", ToolID: "t1"},
	}
	f.limits = []core.RateLimit{{
		Window:      "5h\n\x1b[2J",
		UsedPercent: 50,
		ResetsAt:    testNow.Add(time.Hour),
	}}
	f.limitsAt = testNow

	h := newHarnessOn(t, f, 120, 35)
	sessOut := h.view()
	hdrOut := h.m.header()
	convoOut := strings.Join(convoTail(h.m.env.st, f.entries["s-0000"], nil, 80, 10), "\n")
	for _, check := range []struct {
		name string
		out  string
	}{
		{"sessions", sessOut},
		{"header", hdrOut},
		{"convo", convoOut},
	} {
		for _, seq := range []string{"\x1b[2J", "\x1b[99H"} {
			if strings.Contains(check.out, seq) {
				t.Errorf("%s leaked raw escape %q", check.name, seq)
			}
		}
	}
	for _, want := range []string{"proj break", "main branch", "opus 5.5", "v2.1", "live name"} {
		if !strings.Contains(ansi.Strip(sessOut), want) {
			t.Errorf("sessions view missing sanitized metadata %q", want)
		}
	}
	if !strings.Contains(ansi.Strip(hdrOut), "5h ") {
		t.Errorf("header missing sanitized limit window: %q", ansi.Strip(hdrOut))
	}
	if !strings.Contains(ansi.Strip(convoOut), "Read Evil") {
		t.Errorf("convo missing sanitized tool name: %q", ansi.Strip(convoOut))
	}
	h.keys("2")
	liveOut := h.view()
	for _, seq := range []string{"\x1b[2J", "\x1b[99H"} {
		if strings.Contains(liveOut, seq) {
			t.Errorf("live view leaked raw escape %q", seq)
		}
	}
	if !strings.Contains(ansi.Strip(liveOut), "live name") || !strings.Contains(ansi.Strip(liveOut), "proj break") {
		t.Errorf("live view missing sanitized metadata:\n%s", ansi.Strip(liveOut))
	}
	h.keys("1", "o")
	trOut := h.view()
	for _, seq := range []string{"\x1b[2J", "\x1b[99H"} {
		if strings.Contains(trOut, seq) {
			t.Errorf("transcript view leaked raw escape %q", seq)
		}
	}
	if !strings.Contains(ansi.Strip(trOut), "Read Evil") {
		t.Errorf("transcript view missing sanitized tool name:\n%s", ansi.Strip(trOut))
	}
	if got := toolName(core.Entry{Tool: dirty}); strings.ContainsAny(got, "\n\x1b") || got != "evil line2" {
		t.Fatalf("toolName = %q", got)
	}
	if got := toolName(core.Entry{Tool: "\n\x1b[2J  "}); got != "tool" {
		t.Fatalf("toolName empty after sanitize = %q, want \"tool\"", got)
	}
}

func TestPreviewCacheHitInvalidatesPendingTimer(t *testing.T) {
	f := bigStore(3, 2)
	h := newHarnessOn(t, f, 120, 35)
	h.m.env.previewDelay = previewDelay

	sv := h.sessions()
	if _, ok := sv.entries["s-0000"]; !ok {
		t.Fatal("expected s-0000 cached initially")
	}
	h.keys("down")
	pending := previewDueMsg{seq: sv.loadSeq}

	h.keys("up")
	beforeCalls := f.entriesCalls.Load()

	h.send(pending)
	if afterCalls := f.entriesCalls.Load(); afterCalls != beforeCalls {
		t.Fatalf("stale previewDueMsg reloaded after cache hit: calls %d -> %d", beforeCalls, afterCalls)
	}
}

func TestMouseLeftOnlyClicks(t *testing.T) {
	h := newHarness(t, 140, 35)
	h.selectTitle("rate limiter")
	h.keys("o")
	h.keys("1")
	_ = h.view()

	var liveHit headerHit
	for _, hit := range h.m.headerHits {
		if hit.tabIdx == -1 && hit.view == viewLive {
			liveHit = hit
			break
		}
	}

	for _, btn := range []tea.MouseButton{tea.MouseRight, tea.MouseMiddle} {
		h.send(tea.MouseClickMsg{X: liveHit.x0, Y: 0, Button: btn})
		if h.m.active != viewSessions {
			t.Fatalf("header click with button %v switched view to %v", btn, h.m.active)
		}
	}

	beforeSel := h.selected().ID
	for _, btn := range []tea.MouseButton{tea.MouseRight, tea.MouseMiddle} {
		h.send(tea.MouseClickMsg{X: 5, Y: 4, Button: btn})
		if h.selected().ID != beforeSel {
			t.Fatalf("sessions click with button %v changed selection", btn)
		}
	}

	h.keys("2")
	rs := h.live().rects()
	beforeFocus := h.live().focus
	for _, btn := range []tea.MouseButton{tea.MouseRight, tea.MouseMiddle} {
		h.send(tea.MouseClickMsg{X: rs[1].x + 3, Y: rs[1].y + 2, Button: btn})
		if h.live().focus != beforeFocus {
			t.Fatalf("live click with button %v changed focus", btn)
		}
	}

	h.keys("3")
	h.send(dailyMsg{})
	top, _ := h.usage().tableRows()
	beforeUsageCursor := h.usage().cursor
	for _, btn := range []tea.MouseButton{tea.MouseRight, tea.MouseMiddle} {
		h.send(tea.MouseClickMsg{X: 5, Y: top + 1 + 2, Button: btn})
		if h.usage().cursor != beforeUsageCursor {
			t.Fatalf("usage click with button %v changed cursor", btn)
		}
	}

	h.keys("4")
	tv := h.transcript()
	foldIdx := -1
	for i, it := range tv.items {
		if it.fold {
			foldIdx = i
			break
		}
	}
	if foldIdx < 0 {
		t.Fatal("expected foldable item in transcript")
	}
	tv.scrollTo(tv.starts[foldIdx])
	y := tv.starts[foldIdx] - tv.offset + 1
	for _, btn := range []tea.MouseButton{tea.MouseRight, tea.MouseMiddle} {
		h.send(tea.MouseClickMsg{X: 10, Y: y, Button: btn})
		if tv.items[foldIdx].expanded {
			t.Fatalf("transcript click with button %v toggled fold", btn)
		}
	}
}

func TestDemoOpenSubagentTranscript(t *testing.T) {
	h := newHarness(t, 140, 35)
	h.selectTitle("rate limiter")
	h.keys("A")
	if h.m.active != viewTranscript {
		t.Fatalf("A did not open subagent transcript: active=%v", h.m.active)
	}
	tv := h.transcript()
	if tv.loadErr != nil {
		t.Fatalf("demo subagent transcript loadErr = %v", tv.loadErr)
	}
	if len(tv.entries) == 0 {
		t.Fatal("demo subagent transcript had zero entries")
	}
	if view := h.view(); !strings.Contains(view, "Limiter.Allow") {
		t.Fatalf("demo subagent transcript missing expected content:\n%s", view)
	}
}
