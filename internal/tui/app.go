// Package tui is the Bubble Tea application: one root model that owns the
// window size, theme, key map and store subscription, and a set of views
// that render sessions into the rectangle they are given.
package tui

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/DanielTso/ccdeck/internal/core"
)

const (
	clockEvery   = 20 * time.Second // re-render so relative times stay true
	statusFor    = 6 * time.Second  // how long a footer message stays
	previewDelay = 120 * time.Millisecond
)

// Model is the root model. Create it with New and run it with
// tea.NewProgram.
type Model struct {
	env    *env
	views  [4]view
	active viewID
	prev   viewID // where back goes from the transcript

	defaultTranscript *transcriptView
	openTabs          []*openTab
	activeTab         int
	headerHits        []headerHit

	themes       []theme
	themeIdx     int
	autoTheme    bool // follow the terminal background until the user picks
	typo         Typography
	statusLine   StatusLine
	saveSettings func(SavedSettings) error

	width, height int
	help          bool
	settings      settingsOverlay

	// noColor is set for a terminal without colour (NO_COLOR, or no
	// colour profile): the terminal's own default colours are left alone.
	noColor bool

	status   statusMsg
	statusID int

	// launching is set while a launch runs: until claude gives the
	// terminal back, or a detached command returns. Further launches are
	// ignored meanwhile, so a double press does not resume twice.
	launching bool

	events <-chan core.Event
	cancel func()
	ready  <-chan struct{} // nil once the store is known to be complete
}

// clockMsg is the periodic re-render tick.
type clockMsg struct{}

// storeEventMsg carries one store event; storeClosedMsg ends the stream.
type (
	storeEventMsg  core.Event
	storeClosedMsg struct{}
	clearStatusMsg struct{ id int }
)

// New builds the root model. It fails on an unknown theme, a bad custom
// theme or a bad key override, naming the offending value.
func New(opts Options) (*Model, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	keys, err := newKeyMap(opts.Keys)
	if err != nil {
		return nil, err
	}
	themes, err := resolveThemes(opts.Themes)
	if err != nil {
		return nil, err
	}
	typo := opts.Typography.withDefaults()
	lay := opts.Layout.withDefaults()
	m := &Model{
		themes:       themes,
		autoTheme:    opts.Theme == "",
		typo:         typo,
		statusLine:   opts.StatusLine,
		saveSettings: opts.SaveSettings,
		activeTab:    -1,
	}
	// Until the program reports the colour profile, NO_COLOR decides, so
	// the first frame does not repaint the terminal either.
	m.noColor, _ = strconv.ParseBool(os.Getenv("NO_COLOR"))
	name := opts.Theme
	if name == "" {
		name = defaultDarkTheme
	}
	if m.themeIdx = m.themeIndex(name); m.themeIdx < 0 {
		return nil, unknownTheme(name, themes)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	home, _ := os.UserHomeDir()
	m.env = &env{
		store:        opts.Store,
		launcher:     opts.Launcher,
		keys:         keys,
		st:           newStylesWith(themes[m.themeIdx], typo, lay),
		now:          now,
		layout:       lay,
		home:         home,
		previewDelay: previewDelay,
		ready:        opts.Ready == nil,
	}
	m.env.setSessions(opts.Store.Sessions())
	m.env.limits, m.env.limitsAt = opts.Store.Limits()
	m.ready = opts.Ready
	m.defaultTranscript = newTranscriptView(m.env)
	m.views = [4]view{
		newSessionsView(m.env),
		newLiveView(m.env),
		newUsageView(m.env),
		m.defaultTranscript,
	}
	m.events, m.cancel = opts.Store.Subscribe()
	return m, nil
}

func unknownTheme(name string, themes []theme) error {
	names := make([]string, len(themes))
	for i, t := range themes {
		names[i] = t.name
	}
	return optionErr("theme", "unknown theme %q (have %s)", name, strings.Join(names, ", "))
}

func (m *Model) themeIndex(name string) int {
	for i, t := range m.themes {
		if t.name == name {
			return i
		}
	}
	return -1
}

func (m *Model) activeView() view {
	if m.active == viewTranscript && m.activeTab >= 0 && m.activeTab < len(m.openTabs) {
		return m.openTabs[m.activeTab].view()
	}
	return m.views[m.active]
}

func (m *Model) bodyHeight() int {
	if m.statusLine.Enabled {
		return max(0, m.height-3)
	}
	return max(0, m.height-2)
}

func (m *Model) resizeViews() tea.Cmd {
	h := m.bodyHeight()
	cmds := make([]tea.Cmd, 0, 4+len(m.openTabs))
	for i := range 3 {
		cmds = append(cmds, m.views[i].SetSize(m.width, h))
	}
	cmds = append(cmds, m.defaultTranscript.SetSize(m.width, h))
	for _, tab := range m.openTabs {
		cmds = append(cmds, tab.view().SetSize(m.width, h))
	}
	return tea.Batch(cmds...)
}

// Init starts the store subscription and the clock, and asks for the
// terminal background when the theme follows it.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.env.wait(m.waitForEvent()), m.env.wait(tickClock())}
	if ready := m.ready; ready != nil {
		select {
		case <-ready: // the scan is complete already: nothing to wait for
			cmds = append(cmds, func() tea.Msg { return readyMsg{} })
		default:
			cmds = append(cmds, m.env.wait(func() tea.Msg { <-ready; return readyMsg{} }))
		}
	}
	if m.autoTheme {
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	for _, v := range m.views {
		cmds = append(cmds, v.Init())
	}
	return tea.Batch(cmds...)
}

// waitForEvent waits for the next store event. Each event re-arms it.
func (m *Model) waitForEvent() tea.Cmd {
	events := m.events
	return func() tea.Msg {
		ev, ok := <-events
		if !ok {
			return storeClosedMsg{}
		}
		return storeEventMsg(ev)
	}
}

func tickClock() tea.Cmd {
	return tea.Tick(clockEvery, func(time.Time) tea.Msg { return clockMsg{} })
}

// Update handles a message.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.headerHits = nil
		return m, m.resizeViews()
	case layoutChangedMsg:
		return m, m.resizeViews()
	case tea.ColorProfileMsg:
		m.noColor = msg.Profile <= colorprofile.ASCII
		return m, nil
	case tea.BackgroundColorMsg:
		if m.autoTheme {
			name := defaultDarkTheme
			if !msg.IsDark() {
				name = defaultLightTheme
			}
			return m, m.setTheme(m.themeIndex(name))
		}
		return m, nil
	case tea.KeyPressMsg:
		return m, m.handleKey(msg)
	case tea.PasteMsg:
		if m.help || m.settings.open {
			return m, nil
		}
		return m, m.activeView().Update(msg)
	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft {
			return m, nil
		}
		if m.help || m.settings.open {
			return m, nil
		}
		if msg.Y == 0 {
			return m, m.handleHeaderClick(msg.X)
		}
		bh := m.bodyHeight()
		if msg.Y < 1 || msg.Y >= 1+bh {
			return m, nil
		}
		msg.Y--
		return m, m.activeView().Update(msg)
	case tea.MouseWheelMsg:
		if m.help || m.settings.open {
			return m, nil
		}
		bh := m.bodyHeight()
		if msg.Y < 1 || msg.Y >= 1+bh {
			return m, nil
		}
		msg.Y--
		return m, m.activeView().Update(msg)
	case storeEventMsg:
		return m, tea.Batch(m.storeEvent(core.Event(msg)), m.env.wait(m.waitForEvent()))
	case storeClosedMsg:
		return m, nil
	case readyMsg:
		if m.env.ready {
			return m, nil
		}
		// Re-read the sessions so the selections settle on the complete
		// list, not on one an event has not caught up with yet.
		m.env.ready, m.ready = true, nil
		return m, m.refresh()
	case clockMsg:
		// Windows reset on the clock, not on store events.
		m.env.limits, m.env.limitsAt = m.env.store.Limits()
		return m, m.env.wait(tickClock())
	case statusMsg:
		m.statusID++
		m.status = msg
		id := m.statusID
		return m, m.env.wait(tea.Tick(statusFor, func(time.Time) tea.Msg { return clearStatusMsg{id} }))
	case clearStatusMsg:
		if msg.id == m.statusID {
			m.status = statusMsg{}
		}
		return m, nil
	case openTabMsg:
		return m, m.openSessionTab(msg.id, msg.title)
	case openDocMsg:
		return m, m.openDocTab(msg.path, msg.title, msg.content)
	case navigateMsg:
		if msg.back {
			target := m.prev
			if target == viewTranscript {
				target = viewSessions
			}
			return m, m.switchTo(target)
		}
		return m, m.switchTo(msg.to)
	case launchMsg:
		if m.launching {
			return m, nil
		}
		if msg.launch.Cmd != nil {
			m.launching = true // runLaunch ends with launchDoneMsg
		}
		return m, runLaunch(msg.launch, msg.what)
	case launchDoneMsg:
		m.launching = false
		cmd := m.refresh()
		if msg.err != nil {
			return m, tea.Batch(cmd, statusErr(msg.err))
		}
		return m, tea.Batch(cmd, status("%s", msg.what))
	}
	return m, m.broadcast(msg)
}

func (m *Model) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	k := m.env.keys
	if msg.String() == "ctrl+c" {
		return m.quit()
	}
	if m.help {
		switch {
		case key.Matches(msg, k.Quit):
			return m.quit()
		case key.Matches(msg, k.Help, k.Back):
			m.help = false
		case key.Matches(msg, k.Theme):
			return m.nextTheme()
		}
		return nil
	}
	if m.settings.open {
		return m.settingsKey(msg)
	}
	v := m.activeView()
	if v.Capturing() {
		return v.Update(msg)
	}
	switch {
	case key.Matches(msg, k.Quit):
		return m.quit()
	case key.Matches(msg, k.Help):
		m.help = true
	case key.Matches(msg, k.Settings):
		m.settings.open = true
	case key.Matches(msg, k.StatusBar):
		m.toggleStatusBar()
		return m.resizeViews()
	case key.Matches(msg, k.Theme):
		return m.nextTheme()
	case key.Matches(msg, k.Sessions):
		return m.switchTo(viewSessions)
	case key.Matches(msg, k.Live):
		return m.switchTo(viewLive)
	case key.Matches(msg, k.Usage):
		return m.switchTo(viewUsage)
	case key.Matches(msg, k.CloseTab):
		if m.active == viewTranscript && m.activeTab >= 0 {
			return m.closeTab(m.activeTab)
		}
	case key.Matches(msg, k.NextTab):
		return m.cycleTab(1)
	case key.Matches(msg, k.PrevTab):
		return m.cycleTab(-1)
	case key.Matches(msg, k.Yank):
		return m.yankSelected()
	case key.Matches(msg, k.Open):
		sel, ok := v.(selector)
		if !ok {
			return v.Update(msg)
		}
		s, ok := sel.Selected()
		if !ok {
			return nil
		}
		return m.openSessionTab(s.ID, "")
	case isOpenTabShortcut(msg.String()):
		idx := int(msg.String()[0] - '4')
		if idx >= 0 && idx < len(m.openTabs) {
			return m.activateTab(idx)
		}
	default:
		return v.Update(msg)
	}
	return nil
}

func isOpenTabShortcut(s string) bool {
	return len(s) == 1 && s[0] >= '4' && s[0] <= '9'
}

func (m *Model) toggleStatusBar() {
	m.statusLine.Enabled = !m.statusLine.Enabled
}

func (m *Model) yankSelected() tea.Cmd {
	if m.active == viewTranscript && m.activeTab >= 0 && m.activeTab < len(m.openTabs) {
		tab := m.openTabs[m.activeTab]
		if tab.kind == tabMarkdown {
			txt := tab.doc.path
			return tea.Batch(tea.SetClipboard(txt), status("Copied: %s", truncate(oneLine(txt), 60)))
		}
		if tab.transcript != nil {
			if txt := tab.transcript.yankText(); txt != "" {
				return tea.Batch(tea.SetClipboard(txt), status("Copied: %s", truncate(oneLine(txt), 60)))
			}
			if tab.transcript.sess.ID != "" {
				cmd := resumeCommand(tab.transcript.sess)
				return tea.Batch(tea.SetClipboard(cmd), status("Copied: %s", cmd))
			}
		}
		return nil
	}
	if sel, ok := m.activeView().(selector); ok {
		if s, ok := sel.Selected(); ok {
			cmd := resumeCommand(s)
			return tea.Batch(tea.SetClipboard(cmd), status("Copied: %s", cmd))
		}
	}
	return nil
}

func resumeCommand(s core.Session) string {
	if s.Source == "agy" {
		return "agy --resume " + s.ID
	}
	return "claude --resume " + s.ID
}

func (m *Model) nextTheme() tea.Cmd {
	m.autoTheme = false
	next := (m.themeIdx + 1) % len(m.themes)
	return tea.Batch(m.setTheme(next), status("Theme: %s", m.themes[next].name))
}

// switchTo makes a view active and tells the views that care that they
// were hidden or shown.
func (m *Model) switchTo(id viewID) tea.Cmd {
	if id == m.active {
		return nil
	}
	if id == viewTranscript && m.activeTab >= 0 && m.activeTab < len(m.openTabs) {
		return m.activateTab(m.activeTab)
	}
	m.prev = viewSessions // back from a tab goes to Sessions
	if id == viewTranscript {
		m.prev = m.active // back from the transcript goes where it was opened
	}
	var cmds []tea.Cmd
	if cur := m.activeView(); cur != nil {
		if sh, ok := cur.(shower); ok {
			cmds = append(cmds, sh.Show(false))
		}
	}
	m.active = id
	if next := m.activeView(); next != nil {
		if sh, ok := next.(shower); ok {
			cmds = append(cmds, sh.Show(true))
		}
	}
	return tea.Batch(cmds...)
}

func (m *Model) quit() tea.Cmd {
	m.cancel()
	return tea.Quit
}

func (m *Model) setTheme(i int) tea.Cmd {
	if i < 0 || i >= len(m.themes) || i == m.themeIdx {
		return nil
	}
	m.themeIdx = i
	return m.applyAppearance()
}

func (m *Model) applyAppearance() tea.Cmd {
	m.headerHits = nil
	m.env.st = newStylesWith(m.themes[m.themeIdx], m.typo, m.env.layout)
	return m.broadcast(themeMsg{})
}

func clampPreviewRatio(r float64) float64 {
	return min(max(r, 0.2), 0.8)
}

func (m *Model) storeEvent(ev core.Event) tea.Cmd {
	switch ev.Kind {
	case core.SessionsChanged:
		return m.refresh()
	case core.EntriesChanged:
		return m.broadcast(entriesChangedMsg{id: ev.SessionID})
	}
	return nil
}

// refresh replaces the session snapshot and the rate limits, and tells
// the views.
func (m *Model) refresh() tea.Cmd {
	m.env.setSessions(m.env.store.Sessions())
	m.env.limits, m.env.limitsAt = m.env.store.Limits()
	for _, tab := range m.openTabs {
		if tab.kind == tabTranscript && tab.transcript.titleOverride == "" {
			if s, ok := m.env.session(tab.key); ok && s.Title != "" {
				tab.title = s.Title
			}
		}
	}
	return m.broadcast(sessionsMsg{})
}

func (m *Model) broadcast(msg tea.Msg) tea.Cmd {
	cmds := make([]tea.Cmd, 0, 4+len(m.openTabs))
	for i := range 3 {
		cmds = append(cmds, m.views[i].Update(msg))
	}
	cmds = append(cmds, m.defaultTranscript.Update(msg))
	for _, tab := range m.openTabs {
		cmds = append(cmds, tab.view().Update(msg))
	}
	return tea.Batch(cmds...)
}

// View renders the whole screen.
func (m *Model) View() tea.View {
	var v tea.View
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	if !m.noColor {
		v.BackgroundColor = m.env.st.theme.background
		v.ForegroundColor = m.env.st.theme.text
	}
	v.WindowTitle = m.windowTitle()
	if m.width <= 0 || m.height <= 0 {
		return v
	}
	body := m.activeView().View()
	var screen string
	if m.statusLine.Enabled {
		screen = m.header() + "\n" + clip(body, m.width, m.bodyHeight()) + "\n" + m.renderStatusBar() + "\n" + m.footer()
	} else {
		screen = m.header() + "\n" + clip(body, m.width, m.bodyHeight()) + "\n" + m.footer()
	}
	switch {
	case m.help:
		screen = m.overlayHelp(screen)
	case m.settings.open:
		screen = m.overlaySettings(screen)
	}
	screen = clip(screen, m.width, m.height)
	v.SetContent(screen)
	return v
}

func (m *Model) windowTitle() string {
	n := 0
	for _, s := range m.env.sessions {
		if s.Status() == core.StatusWaiting {
			n++
		}
	}
	if n > 0 {
		return "ccdeck · " + itoa(n) + " waiting"
	}
	return "ccdeck"
}

// footer is a transient message, or the active view's key hints.
func (m *Model) footer() string {
	st := m.env.st
	if m.status.text != "" {
		style := st.text
		if m.status.isErr {
			style = st.err
		}
		return " " + style.Render(truncate(oneLine(m.status.text), m.width-2))
	}
	global := renderHints(st, []key.Binding{m.env.keys.Settings, m.env.keys.Help, m.env.keys.Quit}, m.width-2)
	local := renderHints(st, m.activeView().Hints(), m.width-width(global)-5)
	gap := max(1, m.width-2-width(local)-width(global))
	return truncate(" "+local+strings.Repeat(" ", gap)+global+" ", m.width)
}

// renderHints lays out "key desc" pairs, dropping whole hints that do not
// fit rather than cutting one in half.
func renderHints(st styles, hints []key.Binding, w int) string {
	var b strings.Builder
	used := 0
	for _, h := range hints {
		k, d := keyLabel(h, 1), h.Help().Desc
		n := width(k) + 1 + width(d)
		if used > 0 {
			n += 2
		}
		if used+n > w {
			break
		}
		if used > 0 {
			b.WriteString("  ")
		}
		b.WriteString(st.key.Render(k) + " " + st.muted.Render(d))
		used += n
	}
	return b.String()
}

// overlayHelp draws the key help box over the centre of the screen.
func (m *Model) overlayHelp(screen string) string {
	box := m.helpBox()
	x := max(0, (m.width-lipgloss.Width(box))/2)
	y := max(0, (m.height-lipgloss.Height(box))/2)
	return lipgloss.NewCompositor(
		lipgloss.NewLayer(screen),
		lipgloss.NewLayer(box).X(x).Y(y).Z(1),
	).Render()
}

// helpBox lists every binding, grouped, in as many columns as fit, using
// the short descriptions when the long ones do not fit.
func (m *Model) helpBox() string {
	st := m.env.st
	inner := m.width - 8
	var body string
	for _, long := range []bool{true, false} {
		blocks := m.helpBlocks(long)
		body = strings.Join(blocks, "\n\n")
		fits := false
		for _, cols := range []int{len(blocks), 2} {
			if g := grid(blocks, cols); lipgloss.Width(g) <= inner && lipgloss.Height(g)+4 <= m.height {
				body, fits = g, true
				break
			}
		}
		if fits {
			break
		}
	}
	body += "\n\n" + st.muted.Render(keyLabel(m.env.keys.Help, 1)+" or "+keyLabel(m.env.keys.Back, 1)+" to close")
	box := st.overlay.Render(body)
	if lipgloss.Width(box) > m.width || lipgloss.Height(box) > m.height {
		box = clip(box, m.width, min(lipgloss.Height(box), m.height)) // too large: cut, never pad
	}
	return box
}

// viewGroups is the key group of each view's own bindings.
var viewGroups = map[viewID]string{
	viewSessions: "sessions", viewLive: "live", viewUsage: "usage", viewTranscript: "transcript",
}

// helpBlocks renders one block per key group active in the current view:
// the shared groups and the view's own.
func (m *Model) helpBlocks(long bool) []string {
	st := m.env.st
	acts := m.env.keys.actions()
	var blocks []string
	for _, g := range keyGroups {
		if !slices.Contains(sharedGroups, g.title) && g.title != viewGroups[m.active] {
			continue
		}
		lines := []string{st.bold.Render(strings.ToUpper(g.title[:1]) + g.title[1:])}
		kw := 0
		for _, a := range g.actions {
			kw = max(kw, width(keyLabel(*acts[a], 2)))
		}
		for _, a := range g.actions {
			b := *acts[a]
			desc := b.Help().Desc
			if l, ok := longHelp[a]; ok && long {
				desc = l
			}
			lines = append(lines, st.key.Render(fit(keyLabel(b, 2), kw))+"  "+st.text.Render(desc))
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	return blocks
}

// grid lays blocks out in rows of cols, every column as wide as its widest
// block, with a blank line between rows.
func grid(blocks []string, cols int) string {
	widths := make([]int, cols)
	for i, b := range blocks {
		widths[i%cols] = max(widths[i%cols], lipgloss.Width(b))
	}
	var rows []string
	for start := 0; start < len(blocks); start += cols {
		var cells []string
		for i := start; i < min(start+cols, len(blocks)); i++ {
			cell := lipgloss.NewStyle().Width(widths[i%cols]).Render(blocks[i])
			if i%cols < cols-1 {
				cell = lipgloss.NewStyle().PaddingRight(4).Render(cell)
			}
			cells = append(cells, cell)
		}
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, cells...))
	}
	return strings.Join(rows, "\n\n")
}

// clip makes s exactly h lines, each at most w cells.
func clip(s string, w, h int) string {
	if h <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for i, l := range lines {
		if width(l) > w {
			lines[i] = truncate(l, w)
		}
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

func itoa(n int) string { return strconv.Itoa(n) }
