package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DanielTso/ccdeck/internal/core"
)

func TestCloseAndEvictTabLifecycle(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "GUIDE.md")
	if err := os.WriteFile(docPath, []byte("# Guide\n\nBody line\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	f := bigStore(maxOpenTabs+2, 4)
	h := newHarnessOn(t, f, 140, 35)

	// Open session 0, then doc tab 1, then switch back to Sessions (!wasActive for tab 0).
	h.selectTitle(f.sessions[0].Title)
	h.keys("o")
	tv0 := h.transcript()
	if !tv0.visible {
		t.Fatal("opened transcript should be visible")
	}

	h.send(openDocMsg{path: docPath, title: "Initial", content: "# Initial\n\nalpha\n"})
	if h.m.views[viewTranscript] != h.m.defaultTranscript {
		t.Fatal("markdown tab should reset views[viewTranscript] to defaultTranscript")
	}
	if tv0.visible {
		t.Fatal("switching to markdown tab should hide previous transcript")
	}

	// Reload existing doc tab updates both tab.title and tab.doc.title.
	h.send(openDocMsg{path: docPath, title: "Updated Title", content: "# Updated\n\nbeta\n"})
	docTab := h.m.openTabs[1]
	if docTab.title != "Updated Title" || docTab.doc.title != "Updated Title" {
		t.Fatalf("doc tab title not updated: tab=%q doc=%q", docTab.title, docTab.doc.title)
	}
	if !strings.Contains(h.view(), "Updated Title") || !strings.Contains(h.view(), "beta") {
		t.Fatalf("reloaded doc tab did not render updated title/content:\n%s", h.view())
	}

	// Switch to Sessions, then close tab 0 while !wasActive and activeTab==1 (markdown).
	h.keys("1")
	_ = h.view() // populate headerHits
	if len(h.m.headerHits) == 0 {
		t.Fatal("headerHits empty after View")
	}
	h.run(h.m.closeTab(0))
	if h.m.headerHits != nil {
		t.Fatal("closeTab must clear headerHits")
	}
	if h.m.views[viewTranscript] != h.m.defaultTranscript {
		t.Fatal("closing tab while landing on markdown must not leave closed transcript pointer")
	}

	// Close remaining tab via WindowSizeMsg + evict check across maxOpenTabs.
	h.run(h.m.closeTab(0))
	var firstTV *transcriptView
	for i := range maxOpenTabs + 1 {
		h.keys("1")
		h.selectTitle(f.sessions[i].Title)
		h.keys("o")
		if i == 0 {
			firstTV = h.transcript()
		}
	}
	if len(h.m.openTabs) != maxOpenTabs {
		t.Fatalf("openTabs = %d, want %d", len(h.m.openTabs), maxOpenTabs)
	}
	if firstTV.visible {
		t.Fatal("evicted tab view must have Show(false) called")
	}

	// WindowSizeMsg clears headerHits.
	_ = h.view()
	h.send(tea.WindowSizeMsg{Width: 130, Height: 32})
	if h.m.headerHits != nil {
		t.Fatal("WindowSizeMsg must clear headerHits")
	}
}

func TestDocTabViewCachesPlainAndMatchSet(t *testing.T) {
	h := newHarness(t, 120, 30)
	h.send(openDocMsg{path: "/tmp/doc.md", title: "Doc", content: "# Title\n\nneedle one\n\nother line\nneedle two\n"})
	dt := h.m.openTabs[0].doc
	if len(dt.plain) != len(dt.lines) || len(dt.plain) == 0 {
		t.Fatalf("plain cache not populated: len(plain)=%d len(lines)=%d", len(dt.plain), len(dt.lines))
	}
	// Mutating raw without setContent/SetSize must NOT trigger relayout inside View().
	savedW := dt.renderW
	dt.raw = "# Changed behind back"
	_ = dt.View()
	if dt.renderW != savedW || strings.Contains(strings.Join(dt.lines, "\n"), "Changed behind back") {
		t.Fatal("View() unexpectedly triggered relayout")
	}
	h.keys("/")
	h.typeText("needle")
	h.keys("enter")
	if len(dt.matches) != 2 || len(dt.matchSet) != 2 {
		t.Fatalf("matches=%v matchSet=%v, want 2 entries", dt.matches, dt.matchSet)
	}
}

func TestSettingsLayoutSyncAndAutoThemeAndStatusBar(t *testing.T) {
	var saved []SavedSettings
	h := newHarness(t, 140, 40, func(o *Options) {
		o.Theme = "" // autoTheme = true
		o.StatusLine = StatusLine{Enabled: false, ShowResources: false, ShowBurnRate: false}
		o.SaveSettings = func(s SavedSettings) error {
			saved = append(saved, s)
			return nil
		}
	})
	if !h.m.autoTheme {
		t.Fatal("expected autoTheme=true when Options.Theme is empty")
	}

	// Toggle g in Sessions updates env.layout.GroupByProject directly.
	h.keys("g")
	if !h.m.env.layout.GroupByProject {
		t.Fatal("g did not update env.layout.GroupByProject")
	}

	// + in Live updates env.layout.LivePanes, and stepping Live Panes in Settings updates liveView immediately.
	h.keys("2", "+")
	if h.m.env.layout.LivePanes != 5 || len(h.live().slots) != 5 {
		t.Fatalf("after +: LivePanes=%d slots=%d, want 5", h.m.env.layout.LivePanes, len(h.live().slots))
	}
	h.keys(",")
	// Move to row 3 ("Live Panes") and press left twice (5 -> 3).
	h.keys("j", "j", "j")
	h.send(tea.KeyPressMsg{Code: tea.KeyLeft})
	h.send(tea.KeyPressMsg{Code: tea.KeyLeft})
	if h.m.env.layout.LivePanes != 3 || len(h.live().slots) != 3 {
		t.Fatalf("Settings Live Panes did not update liveView: LivePanes=%d slots=%d", h.m.env.layout.LivePanes, len(h.live().slots))
	}

	// Saving while autoTheme is true preserves Theme == "".
	h.keys("s")
	if len(saved) != 1 || saved[0].Theme != "" || !saved[0].Layout.GroupByProject || saved[0].Layout.LivePanes != 3 {
		t.Fatalf("saved with autoTheme = %+v", saved)
	}

	// Cycling Theme explicitly disables autoTheme and saves chosen theme name.
	h.keys("esc", "T", ",", "s", "esc")
	if h.m.autoTheme || saved[1].Theme == "" {
		t.Fatalf("after explicit T: autoTheme=%v saved.Theme=%q", h.m.autoTheme, saved[1].Theme)
	}

	// { and } in Live update PreviewRatio and resize sessionsView too.
	beforeRatio := h.m.env.layout.PreviewRatio
	beforePrevW := h.sessions().layout().prevW
	h.keys("}")
	if h.m.env.layout.PreviewRatio <= beforeRatio || h.sessions().layout().prevW <= beforePrevW {
		t.Fatalf("GrowSplit in Live did not propagate to sessionsView: ratio %g->%g prevW %d->%d",
			beforeRatio, h.m.env.layout.PreviewRatio, beforePrevW, h.sessions().layout().prevW)
	}

	// toggleStatusBar only flips Enabled and never overwrites ShowResources or ShowBurnRate.
	if got := h.m.renderStatusBar(); got != "" {
		t.Fatalf("renderStatusBar when disabled = %q, want empty", got)
	}
	h.keys("B")
	if !h.m.statusLine.Enabled || h.m.statusLine.ShowResources || h.m.statusLine.ShowBurnRate {
		t.Fatalf("toggleStatusBar mutated ShowResources/ShowBurnRate: %+v", h.m.statusLine)
	}
	h.keys("B")
	if h.m.statusLine.Enabled {
		t.Fatal("second B did not disable status bar")
	}
}

func TestStatusBarDeduplicatesSharedPID(t *testing.T) {
	f := bigStore(3, 2)
	for i := range 3 {
		pid := 4242
		if i == 2 {
			pid = 9999
		}
		f.sessions[i].Live = &core.Live{
			PID:         pid,
			Status:      core.StatusBusy,
			StatusSince: testNow,
			Resources: &core.Resources{
				ProcCount:  2,
				CPUPercent: 25.0,
				RSSBytes:   100 << 20,
			},
		}
	}
	h := newHarnessOn(t, f, 140, 35, func(o *Options) {
		o.StatusLine = StatusLine{Enabled: true, ShowResources: true, ShowBurnRate: true}
	})
	bar := ansi.Strip(h.m.renderStatusBar())
	// Sessions 0 and 1 share PID 4242, session 2 has PID 9999 -> 2 unique PIDs => 4 procs, 50.0% CPU, 200M RAM.
	for _, want := range []string{"3 live", "(4 procs)", "50.0%", "200M"} {
		if !strings.Contains(bar, want) {
			t.Errorf("status bar %q missing %q", bar, want)
		}
	}
}

func TestSettingsBoxClipsOnNarrowTerminal(t *testing.T) {
	h := newHarness(t, 30, 18)
	h.keys(",")
	v := h.m.View().Content
	for i, l := range strings.Split(v, "\n") {
		if w := ansi.StringWidth(l); w > 30 {
			t.Errorf("narrow settings line %d width %d > 30: %q", i, w, ansi.Strip(l))
		}
	}
}

func TestDensityComfortableVsCompact(t *testing.T) {
	compact := newHarness(t, 120, 35, func(o *Options) {
		o.Typography.Density = "compact"
	})
	comfy := newHarness(t, 120, 35, func(o *Options) {
		o.Typography.Density = "comfortable"
	})

	// Overlay padding differs between compact and comfortable.
	if lipgloss.Width(compact.m.helpBox()) >= lipgloss.Width(comfy.m.helpBox()) {
		t.Fatalf("expected comfortable helpBox wider than compact: compact=%d comfy=%d",
			lipgloss.Width(compact.m.helpBox()), lipgloss.Width(comfy.m.helpBox()))
	}

	// Header leading space differs between compact and comfortable.
	if !strings.HasPrefix(ansi.Strip(comfy.m.header()), "  ccdeck") {
		t.Fatalf("comfortable header missing extra leading padding: %q", ansi.Strip(comfy.m.header()))
	}

	// convoTail adds breathing-room lines between assistant/tool blocks in comfortable density.
	entries := []core.Entry{
		{Kind: core.EntryPrompt, Text: "Hello"},
		{Kind: core.EntryText, Text: "Thinking about it."},
		{Kind: core.EntryToolUse, Tool: "Read", Text: "a.go"},
		{Kind: core.EntryToolResult, Text: "ok"},
		{Kind: core.EntryText, Text: "Done."},
	}
	cLines := convoTail(compact.m.env.st, entries, nil, 60, 20)
	fLines := convoTail(comfy.m.env.st, entries, nil, 60, 20)
	if len(fLines) <= len(cLines) {
		t.Fatalf("comfortable convoTail (%d lines) should have more spacing than compact (%d lines)", len(fLines), len(cLines))
	}

	// Transcript view adds spacing between non-prompt items in comfortable density.
	compact.openTranscript("rate limiter")
	comfy.openTranscript("rate limiter")
	if comfy.transcript().total() <= compact.transcript().total() {
		t.Fatalf("comfortable transcript total (%d) should exceed compact (%d)",
			comfy.transcript().total(), compact.transcript().total())
	}
}

func TestASCIIStatusGlyphsAndOnStyles(t *testing.T) {
	h := newHarness(t, 140, 35, func(o *Options) {
		o.Typography.Glyphs = "ascii"
	})
	st := h.m.env.st
	want := map[core.Status]string{
		core.StatusBusy:    "*",
		core.StatusIdle:    "o",
		core.StatusWaiting: "!",
		core.StatusEnded:   ".",
		core.StatusUnknown: "?",
	}
	for s, g := range want {
		if got := st.statusGlyph(s); got != g {
			t.Errorf("ascii statusGlyph(%s) = %q, want %q", s, got, g)
		}
		if got := ansi.Strip(st.mark(s)); got != g {
			t.Errorf("ascii mark(%s) = %q, want %q", s, got, g)
		}
		if !strings.HasPrefix(ansi.Strip(st.badge(s)), g+" ") {
			t.Errorf("ascii badge(%s) = %q, want prefix %q", s, ansi.Strip(st.badge(s)), g+" ")
		}
	}
	counts := ansi.Strip(h.m.counts(false))
	if !isPureASCII(counts) {
		t.Errorf("ascii Model.counts = %q contains non-ASCII", counts)
	}
	hdr := ansi.Strip(h.m.header())
	if !strings.Contains(hdr, counts) {
		t.Errorf("ascii Model.header = %q missing counts %q", hdr, counts)
	}
	h.keys("o")
	tabHdr := ansi.Strip(h.m.header())
	if !strings.Contains(tabHdr, "|") || !strings.Contains(tabHdr, " x") {
		t.Errorf("ascii Model.header with open tab missing ASCII gutter/closeTab: %q", tabHdr)
	}

	// st.on(bg) propagates background to brand, tab, tabActive, and key.
	on := newStyles(builtins[0]).on(builtins[0].surface)
	for name, rendered := range map[string]string{
		"brand":     on.brand.Render("x"),
		"tab":       on.tab.Render("x"),
		"tabActive": on.tabActive.Render("x"),
		"key":       on.key.Render("x"),
	} {
		if !strings.Contains(rendered, "48;") {
			t.Errorf("on(bg) %s missing background: %q", name, rendered)
		}
	}
}

func TestPaneChromeSectionHeadersInSourceAndProjectModes(t *testing.T) {
	ember, _ := builtin("ember")
	for _, mode := range []string{"by-source", "by-project"} {
		st := newStylesWith(ember, Typography{}, Layout{PaneColorMode: mode})
		c0 := st.paneChrome("list", 0, core.Session{}, false)
		c1 := st.paneChrome("usage_models", 1, core.Session{}, false)
		if c0.titleStyle.GetForeground() != ember.panePalette[0] {
			t.Errorf("%s list header fg = %v, want panePalette[0]", mode, c0.titleStyle.GetForeground())
		}
		if c1.titleStyle.GetForeground() != ember.panePalette[1] {
			t.Errorf("%s usage_models header fg = %v, want panePalette[1]", mode, c1.titleStyle.GetForeground())
		}
	}
}

func TestOptionsValidatePaneSlots(t *testing.T) {
	h := newHarness(t, 80, 24)
	for _, bad := range []string{"live_0", "live_17", "live_01", "bogus", "live_"} {
		o := Options{
			Store:    h.store,
			Launcher: h.l,
			Layout: Layout{
				Panes: map[string]PaneColorSpec{bad: {Border: "#fff"}},
			},
		}
		err := o.validate()
		var oe *OptionError
		if !errors.As(err, &oe) || oe.Key != "layout.panes."+bad {
			t.Errorf("slot %q: err=%v oe=%+v, want key layout.panes.%s", bad, err, oe, bad)
		}
	}
	o := Options{
		Store:    h.store,
		Launcher: h.l,
		Layout: Layout{
			Panes: map[string]PaneColorSpec{
				"list":          {Border: "#111"},
				"preview":       {Border: "#222"},
				"usage_summary": {Border: "#333"},
				"usage_models":  {Border: "#444"},
				"live_1":        {Border: "#555"},
				"live_16":       {Border: "#666"},
			},
		},
	}
	if err := o.validate(); err != nil {
		t.Fatalf("valid slots rejected: %v", err)
	}
}

func TestExtractMarkdownPathsUTF8Boundary(t *testing.T) {
	dir := t.TempDir()
	readme := filepath.Join(dir, "README.md")
	spec := filepath.Join(dir, "SPEC.md")
	for _, p := range []string{readme, spec} {
		if err := os.WriteFile(p, []byte("# doc\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries := []core.Entry{
		// Non-breaking space (\u00a0) and ideographic space (\u3000) are valid UTF-8 space boundaries;
		// a CJK word rune directly before README.md is NOT a boundary.
		{Kind: core.EntryText, Text: "See\u00a0README.md and 読SPEC.md"},
	}
	got := extractMarkdownPaths(entries, dir)
	if len(got) != 1 || got[0] != readme {
		t.Fatalf("extractMarkdownPaths UTF-8 boundary = %v, want [%s]", got, readme)
	}
}
