package tui

import (
	"fmt"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/DanielTso/ccdeck/internal/core"
)

// view is one screen of the application. The root model owns the header,
// footer and help overlay; a view owns the rectangle between them.
//
// Views share one *env, which the root keeps current: the latest session
// snapshot, styles and key map. When those change the root sends
// sessionsMsg or themeMsg to every view.
type view interface {
	// Init returns commands to run once at start-up.
	Init() tea.Cmd
	// SetSize gives the view its rectangle and returns any commands the new
	// size calls for.
	SetSize(width, height int) tea.Cmd
	// Update handles a message. Key and mouse messages reach only the
	// active view (mouse coordinates relative to the view); everything else
	// reaches every view.
	Update(msg tea.Msg) tea.Cmd
	// View renders exactly the rectangle last given to SetSize.
	View() string
	// Capturing reports whether a text input has focus, in which case the
	// view receives every key and global shortcuts are off.
	Capturing() bool
	// Hints are the bindings the footer shows for the view's current state.
	Hints() []key.Binding
}

// selector is implemented by views that have a selected session, which
// the open action shows in the transcript.
type selector interface {
	Selected() (core.Session, bool)
}

// shower is implemented by views that work only while on screen, such as
// following conversations or polling daily totals. The root tells them
// when they are shown and hidden.
type shower interface {
	Show(visible bool) tea.Cmd
}

// viewID names the views; the order is the order of the tabs.
type viewID int

const (
	viewSessions viewID = iota
	viewLive
	viewUsage
	viewTranscript
)

var viewTitles = [...]string{"Sessions", "Live", "Usage", "Transcript"}

// env is the state every view reads.
type env struct {
	store    core.Store
	launcher core.Launcher
	keys     keyMap
	st       styles
	now      func() time.Time
	layout   Layout
	home     string // replaced by "~" in paths

	// sessions is the latest snapshot, most recently active first. Views
	// must not modify it.
	sessions []core.Session
	byID     map[string]core.Session

	// limits are the account's rate-limit windows from the store, and
	// limitsAt when they were reported; empty when the store has none.
	limits   []core.RateLimit
	limitsAt time.Time

	// previewDelay debounces loading entries while the selection moves.
	previewDelay time.Duration

	// waiting, when set, is applied to every command that waits for a
	// timer or for the store rather than doing work (see wait). Tests set
	// it to tell those commands apart: they deliver such messages
	// themselves, and wait for every other command to finish.
	waiting func(tea.Cmd) tea.Cmd

	// ready is set once the store's start-up scan is complete: from then
	// on a selection stays on its session, picked by the user or not.
	ready bool
}

// wait marks cmd as one that waits for a timer or for the store.
func (e *env) wait(cmd tea.Cmd) tea.Cmd {
	if cmd == nil || e.waiting == nil {
		return cmd
	}
	return e.waiting(cmd)
}

// homePath shortens a path under the home directory to start with "~".
func (e *env) homePath(p string) string {
	if e.home != "" && (p == e.home || strings.HasPrefix(p, e.home+string(os.PathSeparator))) {
		return "~" + p[len(e.home):]
	}
	return p
}

// setSessions replaces the session snapshot and its ID lookup index.
func (e *env) setSessions(ss []core.Session) {
	e.sessions = ss
	e.byID = make(map[string]core.Session, len(ss))
	for _, s := range ss {
		e.byID[s.ID] = s
	}
}

// session returns a session from the current snapshot by ID.
func (e *env) session(id string) (core.Session, bool) {
	if id == "" {
		return core.Session{}, false
	}
	if e.byID != nil {
		s, ok := e.byID[id]
		return s, ok
	}
	for _, s := range e.sessions {
		if s.ID == id {
			return s, true
		}
	}
	return core.Session{}, false
}

// Messages shared between the root and the views.
type (
	// sessionsMsg tells views that env.sessions was replaced.
	sessionsMsg struct{}
	// entriesChangedMsg tells views a session's conversation grew.
	entriesChangedMsg struct{ id string }
	// themeMsg tells views that env.st was replaced.
	themeMsg struct{}
	// readyMsg says the store's start-up scan is complete.
	readyMsg struct{}
	// layoutChangedMsg notifies the root that shared layout preferences changed.
	layoutChangedMsg struct{}
	// openTabMsg opens a session or subagent transcript in a non-destructive tab.
	openTabMsg struct {
		id    string
		title string
	}
	// openDocMsg opens a Markdown file in a non-destructive document tab.
	openDocMsg struct {
		path    string
		title   string
		content string
	}
	// navigateMsg asks the root to switch views, or to go back to the
	// previous one.
	navigateMsg struct {
		to   viewID
		back bool
	}
	// statusMsg puts a transient message in the footer.
	statusMsg struct {
		text  string
		isErr bool
	}
	// launchMsg asks the root to run a launch built in a command.
	launchMsg struct {
		launch core.Launch
		what   string
	}
	// launchDoneMsg reports the end of a launched command.
	launchDoneMsg struct {
		what string
		err  error
	}
)

func goBack() tea.Msg { return navigateMsg{back: true} }

func status(format string, args ...any) tea.Cmd {
	return func() tea.Msg { return statusMsg{text: fmt.Sprintf(format, args...)} }
}

func statusErr(err error) tea.Cmd {
	return func() tea.Msg { return statusMsg{text: err.Error(), isErr: true} }
}

// runLaunch runs a launch: in the background when it is detached,
// otherwise by suspending the UI and handing the terminal over.
func runLaunch(l core.Launch, what string) tea.Cmd {
	if l.Cmd == nil {
		return statusErr(fmt.Errorf("%s: the launcher returned no command", what))
	}
	if !l.Detached {
		return tea.ExecProcess(l.Cmd, func(err error) tea.Msg { return launchDoneMsg{what: what, err: err} })
	}
	c := l.Cmd
	return func() tea.Msg {
		if c.Stdout != nil || c.Stderr != nil {
			return launchDoneMsg{what: what, err: c.Run()}
		}
		out, err := c.CombinedOutput()
		if msg := strings.TrimSpace(string(out)); err != nil && msg != "" {
			err = fmt.Errorf("%w: %s", err, oneLine(msg))
		}
		return launchDoneMsg{what: what, err: err}
	}
}

// Actions every view offers on a session. A live session is never resumed
// a second time: it is focused, or the user is told where it runs.

// resumeOrFocus focuses a live session and resumes an ended one. It reads
// the session afresh so a session that just started or ended is handled
// as it is now.
func resumeOrFocus(e *env, s core.Session) tea.Cmd {
	if fresh, ok := e.store.Session(s.ID); ok {
		s = fresh
	}
	if s.Live != nil {
		// Focus queries tmux, so it runs in a command, not in Update.
		return func() tea.Msg {
			l, ok := e.launcher.Focus(s)
			if !ok {
				return statusMsg{text: fmt.Sprintf("%s is already running%s; it cannot be reached from here", quote(s.Title), where(s))}
			}
			return launchMsg{launch: l, what: "Focused " + quote(s.Title)}
		}
	}
	return buildLaunch("Resumed "+quote(s.Title), func() (core.Launch, error) { return e.launcher.Resume(s, false) })
}

// buildLaunch builds a launch in a command, because the launcher stats the
// project directory and searches PATH, either of which can block. The root
// runs the launch, one at a time.
func buildLaunch(what string, build func() (core.Launch, error)) tea.Cmd {
	return func() tea.Msg {
		l, err := build()
		if err != nil {
			return statusMsg{text: err.Error(), isErr: true}
		}
		return launchMsg{launch: l, what: what}
	}
}

func quote(title string) string { return "“" + truncate(oneLine(title), 40) + "”" }

func where(s core.Session) string {
	if s.Live == nil {
		return ""
	}
	if s.Live.Name != "" {
		return fmt.Sprintf(" as %s (pid %d)", s.Live.Name, s.Live.PID)
	}
	return fmt.Sprintf(" (pid %d)", s.Live.PID)
}

// inputStyles styles a text input from the theme.
func inputStyles(st styles) textInputStyles {
	return textInputStyles{
		Prompt:      st.accent,
		Text:        st.text,
		Placeholder: st.muted,
		Cursor:      st.accent.Reverse(true),
	}
}

// hint is a footer-only binding for keys that are not configurable, such
// as those of a focused text input.
func hint(keys, desc string) key.Binding {
	return key.NewBinding(key.WithKeys(keys), key.WithHelp("", desc))
}

// withDesc is a copy of b described as desc in the footer.
func withDesc(b key.Binding, desc string) key.Binding {
	b.SetHelp(b.Help().Key, desc)
	return b
}

// wheelDelta is how many lines one wheel notch scrolls, signed: negative
// is up. Zero for other buttons.
func wheelDelta(m tea.MouseWheelMsg) int {
	switch m.Button {
	case tea.MouseWheelUp:
		return -wheelLines
	case tea.MouseWheelDown:
		return wheelLines
	}
	return 0
}

const wheelLines = 3
