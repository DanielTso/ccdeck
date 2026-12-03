package tui

import (
	"errors"
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DanielTso/ccdeck/internal/core"
)

func isPureASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return utf8.ValidString(s)
}

func TestGlyphSetsAndASCIIInvariant(t *testing.T) {
	for _, mode := range []string{"", "unicode", "nerd", "ascii"} {
		g := resolveGlyphs(mode)
		for _, st := range []core.Status{
			core.StatusBusy, core.StatusIdle, core.StatusWaiting, core.StatusEnded, core.StatusUnknown,
		} {
			if g.status(st) == "" {
				t.Errorf("mode %q: status %q is empty", mode, st)
			}
		}
		if g.tool == "" || g.thinking == "" || g.branch == "" || g.folder == "" || g.pin == "" || g.closeTab == "" {
			t.Errorf("mode %q: missing core glyphs: %+v", mode, g)
		}
	}

	ascii := resolveGlyphs("ascii")
	for name, val := range map[string]string{
		"busy":     ascii.busy,
		"idle":     ascii.idle,
		"waiting":  ascii.waiting,
		"ended":    ascii.ended,
		"unknown":  ascii.unknown,
		"tool":     ascii.tool,
		"result":   ascii.result,
		"errMark":  ascii.errMark,
		"thinking": ascii.thinking,
		"branch":   ascii.branch,
		"folder":   ascii.folder,
		"pin":      ascii.pin,
		"closeTab": ascii.closeTab,
		"cpu":      ascii.cpu,
		"ram":      ascii.ram,
		"burn":     ascii.burn,
		"ellipsis": ascii.ellipsis,
		"prompt":   ascii.prompt,
		"rule":     ascii.rule,
		"gutter":   ascii.gutter,
		"quote":    ascii.quote,
		"bullet":   ascii.bullet,
	} {
		if !isPureASCII(val) {
			t.Errorf("ascii glyph %s = %q contains non-ASCII runes", name, val)
		}
	}
	if ascii.closeTab != "x" {
		t.Errorf("ascii closeTab = %q, want x", ascii.closeTab)
	}
	if resolveGlyphs("unicode").closeTab != "×" {
		t.Errorf("unicode closeTab = %q, want ×", resolveGlyphs("unicode").closeTab)
	}
}

func TestBorderPresetsAndASCII(t *testing.T) {
	tests := []struct {
		preset string
		wantTL string
	}{
		{"", "╭"},
		{"rounded", "╭"},
		{"sharp", "┌"},
		{"thick", "┏"},
		{"minimal", " "},
	}
	for _, tt := range tests {
		n, f, w := resolveBorders(Typography{Glyphs: "unicode", Borders: tt.preset})
		if n.tl != tt.wantTL {
			t.Errorf("preset %q tl = %q, want %q", tt.preset, n.tl, tt.wantTL)
		}
		if f != borderHeavy {
			t.Errorf("preset %q focused = %+v, want borderHeavy", tt.preset, f)
		}
		if w != borderDouble {
			t.Errorf("preset %q waiting = %+v, want borderDouble", tt.preset, w)
		}
	}

	for _, preset := range []string{"rounded", "sharp", "thick", "minimal"} {
		n, f, w := resolveBorders(Typography{Glyphs: "ascii", Borders: preset})
		for label, b := range map[string]border{"normal": n, "focused": f, "waiting": w} {
			for _, part := range []string{b.tl, b.tr, b.bl, b.br, b.h, b.v} {
				if !isPureASCII(part) {
					t.Errorf("ascii preset %q %s border part %q is not ASCII", preset, label, part)
				}
			}
		}
		if f.tl != "#" || w.tl != "=" {
			t.Errorf("ascii preset %q: focused.tl=%q waiting.tl=%q, want # and =", preset, f.tl, w.tl)
		}
	}
}

func TestTabularFormattingWidths(t *testing.T) {
	cpuVals := []float64{-1, math.NaN(), 0, 0.6, 46.2, 99.9, 100, 320}
	for _, v := range cpuVals {
		got := formatCPU(v)
		if len(got) != 5 {
			t.Errorf("formatCPU(%v) = %q (len %d), want 5", v, got, len(got))
		}
	}
	if got := formatCPU(46.2); got != "46.2%" {
		t.Errorf("formatCPU(46.2) = %q", got)
	}

	memVals := []int64{0, -100, 512 << 10, 9 << 20, 312 << 20, 1536 << 20, 16 << 30, 128 << 30}
	for _, v := range memVals {
		got := formatBytesMB(v)
		if len(got) != 5 {
			t.Errorf("formatBytesMB(%d) = %q (len %d), want 5", v, got, len(got))
		}
	}
	if got := formatBytesMB(312 << 20); got != " 312M" {
		t.Errorf("formatBytesMB(312M) = %q", got)
	}

	burnVals := []int64{-5, 0, 42, 950, 1500, 124000, 1240000}
	for _, v := range burnVals {
		got := formatBurnRate(v)
		if len(got) != 7 {
			t.Errorf("formatBurnRate(%d) = %q (len %d), want 7", v, got, len(got))
		}
	}
}

func TestPaneChromeModesAndPriority(t *testing.T) {
	ember, _ := builtin("ember")
	claudeBusy := core.Session{
		ID: "s1", Source: "claude", ProjectDir: "/src/alpha",
		Live: &core.Live{Status: core.StatusBusy},
	}
	agyIdle := core.Session{
		ID: "s2", Source: "agy", ProjectDir: "/src/beta",
		Live: &core.Live{Status: core.StatusIdle},
	}
	waiting := core.Session{
		ID: "s3", Source: "claude", ProjectDir: "/src/alpha",
		Live: &core.Live{Status: core.StatusWaiting},
	}

	t.Run("palette mode cycles and waiting overrides", func(t *testing.T) {
		st := newStylesWith(ember, Typography{Borders: "sharp"}, Layout{PaneColorMode: "palette"})
		c0 := st.paneChrome("live_1", 0, claudeBusy, false)
		c1 := st.paneChrome("live_2", 1, agyIdle, false)
		if c0.border != borderSharp || c1.border != borderSharp {
			t.Fatalf("unfocused borders = %+v / %+v, want sharp", c0.border, c1.border)
		}
		if c0.borderStyle.GetForeground() == c1.borderStyle.GetForeground() {
			t.Error("pane 0 and pane 1 should have different palette border colours")
		}
		cf := st.paneChrome("live_2", 1, agyIdle, true)
		if cf.border != borderHeavy || !cf.badgeStyle.GetBold() {
			t.Errorf("focused chrome = %+v, want borderHeavy and bold badge", cf)
		}
		cw := st.paneChrome("live_1", 0, waiting, true)
		if cw.border != borderDouble {
			t.Errorf("waiting border = %+v, want borderDouble", cw.border)
		}
		if cw.borderStyle.GetForeground() != st.statusStyle(core.StatusWaiting).GetForeground() {
			t.Error("waiting border colour must use status waiting colour")
		}
	})

	t.Run("by-source mode distinguishes claude and agy", func(t *testing.T) {
		st := newStylesWith(ember, Typography{}, Layout{PaneColorMode: "by-source"})
		cc := st.paneChrome("live_1", 0, claudeBusy, false)
		ca := st.paneChrome("live_2", 0, agyIdle, false)
		if cc.borderStyle.GetForeground() != ember.panePalette[0] {
			t.Errorf("claude border = %v, want panePalette[0]", cc.borderStyle.GetForeground())
		}
		if ca.borderStyle.GetForeground() != ember.panePalette[1] {
			t.Errorf("agy border = %v, want panePalette[1]", ca.borderStyle.GetForeground())
		}
	})

	t.Run("by-project mode hashes deterministically", func(t *testing.T) {
		st := newStylesWith(ember, Typography{}, Layout{PaneColorMode: "by-project"})
		a1 := st.paneChrome("live_1", 0, claudeBusy, false)
		a2 := st.paneChrome("live_2", 5, waiting, false)
		if a1.titleStyle.GetForeground() != a2.titleStyle.GetForeground() {
			t.Error("same project should resolve the same base accent colour")
		}
	})

	t.Run("uniform mode and explicit slot override", func(t *testing.T) {
		st := newStylesWith(ember, Typography{}, Layout{
			PaneColorMode: "uniform",
			PaneColors:    []string{"#123456"},
			Panes: map[string]PaneColorSpec{
				"live_1": {Border: "#abcdef", Title: "#112233", Badge: "#445566"},
			},
		})
		u := st.paneChrome("live_2", 0, agyIdle, false)
		if u.borderStyle.GetForeground() != ember.border {
			t.Errorf("uniform unfocused border = %v, want theme.border", u.borderStyle.GetForeground())
		}
		uf := st.paneChrome("live_2", 0, agyIdle, true)
		if uf.borderStyle.GetForeground() != ember.borderFocused {
			t.Errorf("uniform focused border = %v, want theme.borderFocused", uf.borderStyle.GetForeground())
		}
		ov := st.paneChrome("live_1", 0, claudeBusy, false)
		wantBorder, _ := parseColor("#abcdef")
		if ov.borderStyle.GetForeground() != wantBorder {
			t.Errorf("override border = %v, want %v", ov.borderStyle.GetForeground(), wantBorder)
		}
		// Waiting still overrides border shape/colour even when Panes[slot].Border is set.
		ovw := st.paneChrome("live_1", 0, waiting, true)
		if ovw.border != borderDouble || ovw.borderStyle.GetForeground() != st.statusStyle(core.StatusWaiting).GetForeground() {
			t.Errorf("waiting must override explicit slot border: %+v", ovw)
		}
	})
}

func TestOptionsValidateNewFields(t *testing.T) {
	h := newHarness(t, 80, 24)
	base := Options{Store: h.store, Launcher: h.l}
	tests := []struct {
		name string
		mod  func(*Options)
		key  string
	}{
		{"live_layout", func(o *Options) { o.Layout.LiveLayout = "spiral" }, "layout.live_layout"},
		{"pane_color_mode", func(o *Options) { o.Layout.PaneColorMode = "rainbow" }, "layout.pane_color_mode"},
		{"pane_colors", func(o *Options) { o.Layout.PaneColors = []string{"#fff", "nope"} }, "layout.pane_colors[1]"},
		{"panes_border", func(o *Options) {
			o.Layout.Panes = map[string]PaneColorSpec{"live_1": {Border: "bad"}}
		}, "layout.panes.live_1.border"},
		{"panes_badge", func(o *Options) {
			o.Layout.Panes = map[string]PaneColorSpec{"preview": {Badge: "999"}}
		}, "layout.panes.preview.badge"},
		{"glyphs", func(o *Options) { o.Typography.Glyphs = "emoji" }, "typography.glyphs"},
		{"borders", func(o *Options) { o.Typography.Borders = "dashed" }, "typography.borders"},
		{"density", func(o *Options) { o.Typography.Density = "airy" }, "typography.density"},
		{"tab_style", func(o *Options) { o.Typography.TabStyle = "dots" }, "typography.tab_style"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := base
			tt.mod(&o)
			err := o.validate()
			var oe *OptionError
			if !errors.As(err, &oe) || oe.Key != tt.key {
				t.Errorf("err = %v (oe=%+v), want key %q", err, oe, tt.key)
			}
			if err != nil && !strings.HasPrefix(err.Error(), "tui: ") {
				t.Errorf("err = %q, want tui: prefix", err)
			}
		})
	}
}
