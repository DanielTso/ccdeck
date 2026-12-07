package tui

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type settingsOverlay struct {
	open   bool
	cursor int
	scroll int
}

type settingsItem struct {
	label string
	value string
	step  func(dir int) tea.Cmd
}

var (
	liveLayoutModes = []string{"auto", "grid", "columns", "rows", "main-side"}
	paneColorModes  = []string{"palette", "by-source", "by-project", "uniform"}
	glyphModes      = []string{"unicode", "nerd", "ascii"}
	borderPresets   = []string{"rounded", "sharp", "thick", "minimal"}
	densityModes    = []string{"compact", "comfortable"}
	tabStyleModes   = []string{"pill", "underline", "bracket"}
)

func cycleChoice(choices []string, cur string, dir int) string {
	idx := slices.Index(choices, cur)
	if idx < 0 {
		idx = 0
	}
	next := (idx + dir + len(choices)) % len(choices)
	return choices[next]
}

func boolLabel(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (m *Model) settingsItems() []settingsItem {
	themeName := ""
	if m.themeIdx >= 0 && m.themeIdx < len(m.themes) {
		themeName = m.themes[m.themeIdx].name
		if m.autoTheme {
			themeName = "auto (" + themeName + ")"
		}
	} else if m.autoTheme {
		themeName = "auto"
	}
	return []settingsItem{
		{
			label: "Theme",
			value: themeName,
			step: func(dir int) tea.Cmd {
				m.autoTheme = false
				next := (m.themeIdx + dir + len(m.themes)) % len(m.themes)
				return m.setTheme(next)
			},
		},
		{
			label: "Pane Color Mode",
			value: m.env.layout.PaneColorMode,
			step: func(dir int) tea.Cmd {
				m.env.layout.PaneColorMode = cycleChoice(paneColorModes, m.env.layout.PaneColorMode, dir)
				return m.applyAppearance()
			},
		},
		{
			label: "Live Layout",
			value: m.env.layout.LiveLayout,
			step: func(dir int) tea.Cmd {
				m.env.layout.LiveLayout = cycleChoice(liveLayoutModes, m.env.layout.LiveLayout, dir)
				if lv, ok := m.views[viewLive].(*liveView); ok {
					return lv.reassign()
				}
				return nil
			},
		},
		{
			label: "Live Panes",
			value: itoa(m.env.layout.LivePanes),
			step: func(dir int) tea.Cmd {
				n := min(max(m.env.layout.LivePanes+dir, 1), maxPanes)
				m.env.layout.LivePanes = n
				if lv, ok := m.views[viewLive].(*liveView); ok {
					return lv.reassign()
				}
				return nil
			},
		},
		{
			label: "Preview Ratio",
			value: fmt.Sprintf("%.0f%%", math.Round(m.env.layout.PreviewRatio*100)),
			step: func(dir int) tea.Cmd {
				r := clampPreviewRatio(m.env.layout.PreviewRatio + float64(dir)*0.05)
				m.env.layout.PreviewRatio = r
				return m.resizeViews()
			},
		},
		{
			label: "Show Preview",
			value: boolLabel(!m.env.layout.HidePreview),
			step: func(int) tea.Cmd {
				m.env.layout.HidePreview = !m.env.layout.HidePreview
				return m.resizeViews()
			},
		},
		{
			label: "Glyphs",
			value: m.typo.Glyphs,
			step: func(dir int) tea.Cmd {
				m.typo.Glyphs = cycleChoice(glyphModes, m.typo.Glyphs, dir)
				return m.applyAppearance()
			},
		},
		{
			label: "Borders",
			value: m.typo.Borders,
			step: func(dir int) tea.Cmd {
				m.typo.Borders = cycleChoice(borderPresets, m.typo.Borders, dir)
				return m.applyAppearance()
			},
		},
		{
			label: "Density",
			value: m.typo.Density,
			step: func(dir int) tea.Cmd {
				m.typo.Density = cycleChoice(densityModes, m.typo.Density, dir)
				return m.applyAppearance()
			},
		},
		{
			label: "Tab Style",
			value: m.typo.TabStyle,
			step: func(dir int) tea.Cmd {
				m.typo.TabStyle = cycleChoice(tabStyleModes, m.typo.TabStyle, dir)
				return m.applyAppearance()
			},
		},
		{
			label: "Markdown",
			value: boolLabel(!m.typo.NoMarkdown),
			step: func(int) tea.Cmd {
				m.typo.NoMarkdown = !m.typo.NoMarkdown
				return m.applyAppearance()
			},
		},
		{
			label: "Italics",
			value: boolLabel(!m.typo.NoItalic),
			step: func(int) tea.Cmd {
				m.typo.NoItalic = !m.typo.NoItalic
				return m.applyAppearance()
			},
		},
		{
			label: "Resource Status Bar",
			value: boolLabel(m.statusLine.Enabled),
			step: func(int) tea.Cmd {
				m.toggleStatusBar()
				return m.resizeViews()
			},
		},
	}
}

func (m *Model) settingsKey(msg tea.KeyPressMsg) tea.Cmd {
	k := m.env.keys
	items := m.settingsItems()
	switch {
	case key.Matches(msg, k.Quit):
		return m.quit()
	case key.Matches(msg, k.Back, k.Settings):
		m.settings.open = false
		return nil
	case key.Matches(msg, k.Up):
		if len(items) > 0 {
			m.settings.cursor = (m.settings.cursor + len(items) - 1) % len(items)
		}
		return nil
	case key.Matches(msg, k.Down):
		if len(items) > 0 {
			m.settings.cursor = (m.settings.cursor + 1) % len(items)
		}
		return nil
	}
	switch msg.String() {
	case "left", "h":
		if m.settings.cursor >= 0 && m.settings.cursor < len(items) {
			return items[m.settings.cursor].step(-1)
		}
	case "right", "l", "enter", "space":
		if m.settings.cursor >= 0 && m.settings.cursor < len(items) {
			return items[m.settings.cursor].step(1)
		}
	case "s":
		return m.saveSettingsCmd()
	}
	return nil
}

func (m *Model) saveSettingsCmd() tea.Cmd {
	if m.saveSettings == nil {
		return status("Settings save is unavailable")
	}
	themeName := ""
	if !m.autoTheme && m.themeIdx >= 0 && m.themeIdx < len(m.themes) {
		themeName = m.themes[m.themeIdx].name
	}
	snapshot := SavedSettings{
		Theme:      themeName,
		Layout:     m.env.layout,
		Typography: m.typo,
		StatusLine: m.statusLine,
	}
	saveFn := m.saveSettings
	return func() tea.Msg {
		if err := saveFn(snapshot); err != nil {
			return statusMsg{text: err.Error(), isErr: true}
		}
		return statusMsg{text: "Saved settings to config.toml"}
	}
}

func (m *Model) overlaySettings(screen string) string {
	box := m.settingsBox()
	x := max(0, (m.width-lipgloss.Width(box))/2)
	y := max(0, (m.height-lipgloss.Height(box))/2)
	return lipgloss.NewCompositor(
		lipgloss.NewLayer(screen),
		lipgloss.NewLayer(box).X(x).Y(y).Z(1),
	).Render()
}

func (m *Model) settingsBox() string {
	st := m.env.st
	items := m.settingsItems()
	if m.settings.cursor >= len(items) {
		m.settings.cursor = max(len(items)-1, 0)
	}

	innerW := min(max(m.width-10, 32), 54)
	labelW := 22
	valW := max(innerW-labelW-5, 10)

	// Allow scrolling when terminal height is tight.
	maxVisible := max(m.height-8, 4)
	if m.settings.cursor < m.settings.scroll {
		m.settings.scroll = m.settings.cursor
	}
	if m.settings.cursor >= m.settings.scroll+maxVisible {
		m.settings.scroll = m.settings.cursor - maxVisible + 1
	}
	m.settings.scroll = min(max(m.settings.scroll, 0), max(len(items)-maxVisible, 0))
	start := m.settings.scroll
	end := min(start+maxVisible, len(items))

	lines := []string{
		st.bold.Render("Settings") + st.muted.Render("  live preview"),
		st.faint.Render(strings.Repeat(st.glyphSet().rule, innerW)),
	}
	for i := start; i < end; i++ {
		it := items[i]
		rs := st
		marker := "  "
		val := it.value
		if i == m.settings.cursor {
			rs = st.on(st.selected)
			marker = rs.marker.Render("▌ ")
			val = "◀ " + it.value + " ▶"
		}
		line := marker + rs.text.Render(fit(it.label, labelW)) + " " + rs.accent.Render(fitRight(val, valW))
		lines = append(lines, line)
	}
	lines = append(lines,
		st.faint.Render(strings.Repeat(st.glyphSet().rule, innerW)),
		st.muted.Render(truncate("↑/↓ select  ←/→ adjust  s save  esc close", innerW)),
	)
	box := st.overlay.Render(strings.Join(lines, "\n"))
	if lipgloss.Width(box) > m.width || lipgloss.Height(box) > m.height {
		box = clip(box, m.width, min(lipgloss.Height(box), m.height))
	}
	return box
}
