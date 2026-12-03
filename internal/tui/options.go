package tui

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DanielTso/ccdeck/internal/core"
)

// Options configures the application. It holds plain values only: the
// caller translates its own configuration into it.
type Options struct {
	// Store is where sessions come from. Required.
	Store core.Store
	// Launcher turns resume, fork, new and focus into commands. Required.
	Launcher core.Launcher
	// Theme is a built-in theme name or a key of Themes. Empty picks a
	// built-in theme that suits the terminal background.
	Theme string
	// Themes are custom themes by name.
	Themes map[string]ThemeSpec
	// Layout holds layout preferences.
	Layout Layout
	// Typography controls icons, borders, density, tabs, and text rendering.
	Typography Typography
	// StatusLine controls what appears in the status line.
	StatusLine StatusLine
	// Keys overrides key bindings: action name to the keys that trigger it,
	// spelled as Bubble Tea spells them ("q", "ctrl+c", "enter", "space",
	// "shift+tab"). Actions not listed keep their defaults. See Actions.
	Keys map[string][]string
	// Now is the clock used for relative times. Nil means time.Now.
	Now func() time.Time
	// Ready is closed when the store's start-up scan is complete. Until
	// then the lists keep their top row selected as sessions arrive; after
	// it the selection stays on its session. Nil means the store is
	// complete from the start.
	Ready <-chan struct{}
	// SaveSettings persists appearance changes made inside the TUI.
	SaveSettings func(SavedSettings) error
}

// SavedSettings is the slice of appearance options persisted back to config.
type SavedSettings struct {
	Theme      string
	Layout     Layout
	Typography Typography
	StatusLine StatusLine
}

// PaneColorSpec holds optional per-pane colour overrides as "#rgb",
// "#rrggbb" or ANSI "0".."255".
type PaneColorSpec struct {
	Border string
	Title  string
	Badge  string
}

// Layout holds layout preferences. Zero values mean defaults.
type Layout struct {
	// PreviewRatio is the share of the width given to the Sessions preview
	// pane, between 0.2 and 0.8. Zero means 0.55.
	PreviewRatio float64
	// HidePreview hides the Sessions preview pane when true; zero value
	// (false) shows the preview.
	HidePreview bool
	// LivePanes is the number of panes in the Live grid, 1 to 16. Zero
	// means 4.
	LivePanes int
	// LiveLayout is the Live grid arrangement: ""/"auto", "grid",
	// "columns", "rows", or "main-side".
	LiveLayout string
	// GroupByProject starts the Sessions list grouped by project.
	GroupByProject bool
	// PaneColorMode controls how live panes pick colours: ""/"palette",
	// "by-source", "by-project", or "uniform".
	PaneColorMode string
	// PaneColors overrides the palette used when PaneColorMode is "palette".
	PaneColors []string
	// Panes holds per-slot colour overrides keyed by slot name.
	Panes map[string]PaneColorSpec
}

// Typography controls icons, borders, density, tabs, and text rendering.
// Zero values mean defaults.
type Typography struct {
	// Glyphs selects the icon set: ""/"unicode", "nerd", or "ascii".
	Glyphs string
	// Borders selects the border preset: ""/"rounded", "sharp", "thick", or "minimal".
	Borders string
	// Density selects spacing density: ""/"compact" or "comfortable".
	Density string
	// TabStyle selects the tab header style: ""/"pill", "underline", or "bracket".
	TabStyle string
	// NoItalic disables italic styling when true.
	NoItalic bool
	// NoMarkdown disables Markdown rendering in EntryText when true.
	NoMarkdown bool
}

// StatusLine controls what appears in the status line.
type StatusLine struct {
	Enabled       bool
	ShowResources bool
	ShowBurnRate  bool
	ShowSelfMem   bool
}

// ThemeSpec is a custom theme: a built-in or another custom theme with some
// colour tokens replaced.
type ThemeSpec struct {
	// Base is the theme to start from: a built-in or another key of
	// Options.Themes, which may itself have a base, up to a small depth.
	// Empty means "ember".
	Base string
	// Colors maps token names (see ThemeTokens) to colours written as
	// "#rrggbb", "#rgb" or an ANSI colour number "0" to "255".
	Colors map[string]string
}

const (
	defaultPreviewRatio  = 0.55
	defaultLivePanes     = 4
	defaultLiveLayout    = "auto"
	defaultPaneColorMode = "palette"

	defaultGlyphs   = "unicode"
	defaultBorders  = "rounded"
	defaultDensity  = "compact"
	defaultTabStyle = "pill"
)

// OptionError is a rejected option value. Key names the option the way the
// config file spells it ("theme", "themes.<name>", "themes.<name>.base",
// "themes.<name>.<token>", "keys.<action>"), so the caller can say where the
// value came from.
type OptionError struct {
	Key string
	Err error
}

func (e *OptionError) Error() string { return "tui: " + e.Err.Error() }

func (e *OptionError) Unwrap() error { return e.Err }

func optionErr(key string, format string, args ...any) error {
	return &OptionError{Key: key, Err: fmt.Errorf(format, args...)}
}

func (o Options) validate() error {
	if o.Store == nil {
		return errors.New("tui: no store")
	}
	if o.Launcher == nil {
		return errors.New("tui: no launcher")
	}
	if err := o.Layout.validate(); err != nil {
		return err
	}
	return o.Typography.validate()
}

func (l Layout) validate() error {
	if r := l.PreviewRatio; r != 0 && (r < 0.2 || r > 0.8) {
		return optionErr("layout.preview_ratio", "preview ratio %g is outside 0.2 to 0.8", r)
	}
	if n := l.LivePanes; n < 0 || n > 16 {
		return optionErr("layout.live_panes", "live panes %d is outside 1 to 16", n)
	}
	switch l.LiveLayout {
	case "", "auto", "grid", "columns", "rows", "main-side":
	default:
		return optionErr("layout.live_layout", "unknown live layout %q (want auto, grid, columns, rows, main-side)", l.LiveLayout)
	}
	switch l.PaneColorMode {
	case "", "palette", "by-source", "by-project", "uniform":
	default:
		return optionErr("layout.pane_color_mode", "unknown pane color mode %q (want palette, by-source, by-project, uniform)", l.PaneColorMode)
	}
	for i, c := range l.PaneColors {
		if _, err := parseColor(c); err != nil {
			return optionErr(fmt.Sprintf("layout.pane_colors[%d]", i), "%v", err)
		}
	}
	for _, slot := range slices.Sorted(maps.Keys(l.Panes)) {
		if !validPaneSlot(slot) {
			return optionErr("layout.panes."+slot, "unknown pane slot %q (want list, preview, usage_summary, usage_models, live_1..live_16)", slot)
		}
		spec := l.Panes[slot]
		for _, f := range []struct {
			name, val string
		}{
			{"border", spec.Border},
			{"title", spec.Title},
			{"badge", spec.Badge},
		} {
			if f.val == "" {
				continue
			}
			if _, err := parseColor(f.val); err != nil {
				return optionErr("layout.panes."+slot+"."+f.name, "%v", err)
			}
		}
	}
	return nil
}

func validPaneSlot(name string) bool {
	switch name {
	case "list", "preview", "usage_summary", "usage_models":
		return true
	}
	rest, ok := strings.CutPrefix(name, "live_")
	if !ok || rest == "" {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	if len(rest) > 1 && rest[0] == '0' {
		return false
	}
	n, err := strconv.Atoi(rest)
	return err == nil && n >= 1 && n <= maxPanes
}

func (t Typography) validate() error {
	switch t.Glyphs {
	case "", "unicode", "nerd", "ascii":
	default:
		return optionErr("typography.glyphs", "unknown glyphs %q (want unicode, nerd, ascii)", t.Glyphs)
	}
	switch t.Borders {
	case "", "rounded", "sharp", "thick", "minimal":
	default:
		return optionErr("typography.borders", "unknown borders %q (want rounded, sharp, thick, minimal)", t.Borders)
	}
	switch t.Density {
	case "", "compact", "comfortable":
	default:
		return optionErr("typography.density", "unknown density %q (want compact, comfortable)", t.Density)
	}
	switch t.TabStyle {
	case "", "underline", "pill", "bracket":
	default:
		return optionErr("typography.tab_style", "unknown tab style %q (want underline, pill, bracket)", t.TabStyle)
	}
	return nil
}

func (l Layout) withDefaults() Layout {
	if l.PreviewRatio == 0 {
		l.PreviewRatio = defaultPreviewRatio
	}
	if l.LivePanes == 0 {
		l.LivePanes = defaultLivePanes
	}
	if l.LiveLayout == "" {
		l.LiveLayout = defaultLiveLayout
	}
	if l.PaneColorMode == "" {
		l.PaneColorMode = defaultPaneColorMode
	}
	return l
}

func (t Typography) withDefaults() Typography {
	if t.Glyphs == "" {
		t.Glyphs = defaultGlyphs
	}
	if t.Borders == "" {
		t.Borders = defaultBorders
	}
	if t.Density == "" {
		t.Density = defaultDensity
	}
	if t.TabStyle == "" {
		t.TabStyle = defaultTabStyle
	}
	return t
}
