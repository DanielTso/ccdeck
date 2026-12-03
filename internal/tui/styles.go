package tui

import (
	"hash/fnv"
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/DanielTso/ccdeck/internal/core"
)

// styles is every style the UI uses, derived from one theme. View code
// takes styles from here and never builds colours of its own.
type styles struct {
	theme  theme
	typo   Typography
	layout Layout
	glyphs glyphSet

	borderNormal  border
	borderFocused border
	borderWaiting border

	noItalic   bool
	noMarkdown bool

	text   lipgloss.Style
	bold   lipgloss.Style // emphasised text: titles, group headers
	muted  lipgloss.Style // secondary text and labels
	faint  lipgloss.Style // rules, separators, empty gauge cells
	accent lipgloss.Style
	err    lipgloss.Style

	brand     lipgloss.Style // the app name in the header
	tab       lipgloss.Style
	tabActive lipgloss.Style
	key       lipgloss.Style // a key in hints and help
	marker    lipgloss.Style // the bar beside the selected row
	selected  color.Color    // background of the selected row

	status map[core.Status]lipgloss.Style
	gauges [3]lipgloss.Style // low, mid, high

	overlay lipgloss.Style // the help box
}

// paneChrome holds the resolved border box and styles for one pane.
type paneChrome struct {
	border      border
	borderStyle lipgloss.Style
	titleStyle  lipgloss.Style
	badgeStyle  lipgloss.Style
}

func newStyles(t theme) styles {
	return newStylesWith(t, Typography{}, Layout{})
}

func newStylesWith(t theme, typo Typography, lay Layout) styles {
	typo = typo.withDefaults()
	lay = lay.withDefaults()
	bNorm, bFocus, bWait := resolveBorders(typo)
	fg := func(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

	var tabActive lipgloss.Style
	switch typo.TabStyle {
	case "underline":
		tabActive = fg(t.text).Bold(true).Underline(true)
	case "bracket":
		tabActive = fg(t.accent).Bold(true)
	default: // "pill"
		tabActive = fg(t.background).Background(t.accent).Bold(true)
	}

	padX := 2
	if typo.Density == "comfortable" {
		padX = 3
	}

	s := styles{
		theme:         t,
		typo:          typo,
		layout:        lay,
		glyphs:        resolveGlyphs(typo.Glyphs),
		borderNormal:  bNorm,
		borderFocused: bFocus,
		borderWaiting: bWait,
		noItalic:      typo.NoItalic,
		noMarkdown:    typo.NoMarkdown,
		text:          fg(t.text),
		bold:          fg(t.text).Bold(true),
		muted:         fg(t.muted),
		faint:         fg(t.border),
		accent:        fg(t.accent),
		err:           fg(t.err).Bold(true),
		brand:         fg(t.accent).Bold(true),
		tab:           fg(t.muted),
		tabActive:     tabActive,
		key:           fg(t.accent),
		marker:        fg(t.accent).Bold(true),
		selected:      t.surface,
		status: map[core.Status]lipgloss.Style{
			core.StatusBusy:    fg(t.busy),
			core.StatusIdle:    fg(t.idle),
			core.StatusWaiting: fg(t.waiting).Bold(true),
			core.StatusEnded:   fg(t.ended),
			core.StatusUnknown: fg(t.unknown),
		},
		gauges: [3]lipgloss.Style{fg(t.gaugeLow), fg(t.gaugeMid), fg(t.gaugeHigh)},
		overlay: lipgloss.NewStyle().
			Border(bNorm.lipgloss()).
			BorderForeground(t.borderFocused).
			Padding(0, padX),
	}
	return s
}

func (s styles) glyphSet() glyphSet {
	if s.glyphs.busy == "" {
		return glyphsUnicode
	}
	return s.glyphs
}

// statusStyle returns the style for a status, falling back to unknown.
func (s styles) statusStyle(st core.Status) lipgloss.Style {
	if v, ok := s.status[st]; ok {
		return v
	}
	return s.status[core.StatusUnknown]
}

// paneChrome resolves the border shape and colours for a pane slot.
// Waiting status always overrides border shape and colour for accessibility;
// focused panes use the heavy/focused border and bold badges.
func (s styles) paneChrome(slot string, index int, sess core.Session, focused bool) paneChrome {
	palette := s.resolvedPanePalette()
	mode := s.layout.PaneColorMode
	if mode == "" {
		mode = defaultPaneColorMode
	}

	paletteAt := func(i int) color.Color {
		idx := i % len(palette)
		if idx < 0 {
			idx += len(palette)
		}
		return palette[idx]
	}

	var baseColor color.Color
	switch mode {
	case "uniform":
		baseColor = s.theme.border
	case "by-source":
		switch sess.Source {
		case "claude":
			baseColor = palette[0]
		case "agy":
			baseColor = paletteAt(1)
		default:
			if sess.ID == "" {
				baseColor = paletteAt(index)
			} else {
				baseColor = s.theme.border
			}
		}
	case "by-project":
		if sess.ID == "" {
			baseColor = paletteAt(index)
		} else {
			h := fnv.New32a()
			_, _ = h.Write([]byte(sess.ProjectDir))
			baseColor = palette[int(h.Sum32()%uint32(len(palette)))]
		}
	default: // "palette"
		baseColor = paletteAt(index)
	}

	borderColor := baseColor
	titleColor := baseColor
	badgeColor := baseColor

	spec, hasSpec := s.layout.Panes[slot]
	hasBorderOverride := false
	hasBadgeOverride := false
	if hasSpec {
		if c, err := parseColor(spec.Border); spec.Border != "" && err == nil {
			borderColor = c
			hasBorderOverride = true
		}
		if c, err := parseColor(spec.Title); spec.Title != "" && err == nil {
			titleColor = c
		}
		if c, err := parseColor(spec.Badge); spec.Badge != "" && err == nil {
			badgeColor = c
			hasBadgeOverride = true
		}
	}

	bNorm, bFocus, bWait := s.borderNormal, s.borderFocused, s.borderWaiting
	if bNorm.h == "" {
		bNorm, bFocus, bWait = resolveBorders(s.typo)
	}

	if sess.Status() == core.StatusWaiting {
		badgeSt := s.statusStyle(core.StatusWaiting)
		if hasBadgeOverride {
			badgeSt = lipgloss.NewStyle().Foreground(badgeColor).Bold(true)
		}
		return paneChrome{
			border:      bWait,
			borderStyle: s.statusStyle(core.StatusWaiting),
			titleStyle:  lipgloss.NewStyle().Foreground(titleColor).Bold(true),
			badgeStyle:  badgeSt,
		}
	}

	if focused {
		fc := borderColor
		if !hasBorderOverride && mode == "uniform" {
			fc = s.theme.borderFocused
		}
		return paneChrome{
			border:      bFocus,
			borderStyle: lipgloss.NewStyle().Foreground(fc).Bold(true),
			titleStyle:  lipgloss.NewStyle().Foreground(titleColor).Bold(true),
			badgeStyle:  lipgloss.NewStyle().Foreground(badgeColor).Bold(true),
		}
	}

	return paneChrome{
		border:      bNorm,
		borderStyle: lipgloss.NewStyle().Foreground(borderColor),
		titleStyle:  lipgloss.NewStyle().Foreground(titleColor),
		badgeStyle:  lipgloss.NewStyle().Foreground(badgeColor),
	}
}

func (s styles) resolvedPanePalette() []color.Color {
	if len(s.layout.PaneColors) > 0 {
		out := make([]color.Color, 0, len(s.layout.PaneColors))
		for _, raw := range s.layout.PaneColors {
			if c, err := parseColor(raw); err == nil {
				out = append(out, c)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return s.theme.panePalette[:]
}
