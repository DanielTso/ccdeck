// Package launch implements core.Launcher: it builds the commands that resume,
// start and focus Claude Code and Antigravity CLI sessions. It never runs them;
// the one exception is the read-only tmux query that Focus needs to find a
// session's pane.
//
// Commands are built as argument vectors and nothing passes through a shell.
// Inside tmux and native terminal tab spawners the vector is handed directly
// as separate arguments.
package launch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/DanielTso/ccdeck/internal/core"
)

// Mode says where a session opens.
type Mode string

// Modes. The values match the [resume] mode setting in the config file.
const (
	ModeAuto       Mode = "auto"        // ModeTmuxWindow inside tmux, native tab if available, ModeSuspend otherwise
	ModeSuspend    Mode = "suspend"     // take over the terminal until the harness exits
	ModeTmuxWindow Mode = "tmux-window" // a new tmux window
	ModeTmuxSplit  Mode = "tmux-split"  // split the current tmux window
	ModeTab        Mode = "tab"         // a new tmux window or native terminal tab
)

// Errors returned, wrapped with detail, when a launch is refused.
var (
	ErrClaudeNotFound  = errors.New("claude binary not found")
	ErrAgyNotFound     = errors.New("agy binary not found")
	ErrTmuxNotFound    = errors.New("tmux not available")
	ErrTabUnsupported  = errors.New("terminal tab launch not supported here")
	ErrNoProjectDir    = errors.New("project directory unavailable")
	ErrLive            = errors.New("session is already running")
	ErrBadMode         = errors.New("unknown resume mode")
	ErrUnsupportedFork = errors.New("forking is not supported for this session")
)

// configDirEnv is the variable Claude Code reads its directory from.
const configDirEnv = "CLAUDE_CONFIG_DIR"

// agyDirEnv is the variable agy reads its directory from.
const agyDirEnv = "ANTIGRAVITY_CLI_DIR"

// focusTimeout bounds the tmux query made by Focus.
const focusTimeout = 2 * time.Second

// maxDepth bounds the walk up a process tree, as a guard against loops.
const maxDepth = 64

// Options configures a Launcher. The zero value is usable: auto mode, claude
// from PATH, the real system.
type Options struct {
	Mode   Mode                // empty means ModeAuto
	Claude string              // binary name or path; empty means "claude"
	Agy    string              // binary name or path; empty means "agy"
	Runner Runner              // nil means the real system
	Procs  Procs               // nil means /proc
	Getenv func(string) string // nil means os.Getenv
	// ClaudeDir is the Claude directory ccdeck reads. When set, claude is
	// started with CLAUDE_CONFIG_DIR pointing at it, so it finds the same
	// sessions and account. Leave it empty for the default ~/.claude with
	// CLAUDE_CONFIG_DIR unset.
	ClaudeDir string
	// AgyDir is the Antigravity CLI directory ccdeck reads. When set, agy is
	// started with ANTIGRAVITY_CLI_DIR pointing at it. Leave it empty for
	// the default directory with ANTIGRAVITY_CLI_DIR unset.
	AgyDir  string
	Environ func() []string // nil means os.Environ
}

// Launcher implements core.Launcher.
type Launcher struct {
	mode   Mode
	claude string
	agy    string
	runner Runner
	procs  Procs
	getenv func(string) string
	// claudeDir is passed to claude as CLAUDE_CONFIG_DIR when not empty.
	claudeDir string
	// agyDir is passed to agy as ANTIGRAVITY_CLI_DIR when not empty.
	agyDir  string
	environ func() []string
}

var _ core.Launcher = (*Launcher)(nil)

// New returns a Launcher for opts.
func New(opts Options) *Launcher {
	l := &Launcher{
		mode:   opts.Mode,
		claude: opts.Claude,
		agy:    opts.Agy,
		runner: opts.Runner,
		procs:  opts.Procs,
		getenv: opts.Getenv,

		claudeDir: opts.ClaudeDir,
		agyDir:    opts.AgyDir,
		environ:   opts.Environ,
	}
	if l.mode == "" {
		l.mode = ModeAuto
	}
	if l.claude == "" {
		l.claude = "claude"
	}
	if l.agy == "" {
		l.agy = "agy"
	}
	if l.runner == nil {
		l.runner = systemRunner{}
	}
	if l.procs == nil {
		l.procs = systemProcs()
	}
	if l.getenv == nil {
		l.getenv = os.Getenv
	}
	if l.environ == nil {
		l.environ = os.Environ
	}
	return l
}

// Resume builds a resume command for s in its project directory. It refuses a
// session that is running, and refuses forking for sessions whose harness does
// not support it.
func (l *Launcher) Resume(s core.Session, fork bool) (core.Launch, error) {
	if s.Live != nil {
		return core.Launch{}, fmt.Errorf("%w: %s is running as pid %d in %s; focus it instead of resuming it",
			ErrLive, label(s), s.Live.PID, orUnknown(s.ProjectDir))
	}
	if s.ID == "" || strings.HasPrefix(s.ID, "-") {
		return core.Launch{}, fmt.Errorf("cannot resume: %q is not a session id", s.ID)
	}
	if s.Source == "agy" {
		if fork {
			return core.Launch{}, fmt.Errorf("%w: agy does not support --fork-session", ErrUnsupportedFork)
		}
		return l.buildAgy(s.ProjectDir, []string{"--resume", s.ID})
	}
	args := []string{"--resume", s.ID}
	if fork {
		args = append(args, "--fork-session")
	}
	return l.buildClaude(s.ProjectDir, args)
}

// New starts a fresh session in dir. It launches claude when available, and
// falls back to agy automatically if claude is not on PATH.
func (l *Launcher) New(dir string) (core.Launch, error) {
	if err := checkDir(dir); err != nil {
		return core.Launch{}, err
	}
	claude, err := l.findClaude()
	if err == nil {
		return l.build(dir, claude, nil, configDirEnv, l.claudeDir)
	}
	if errors.Is(err, ErrClaudeNotFound) {
		if agy, agyErr := l.findAgy(); agyErr == nil {
			return l.build(dir, agy, nil, agyDirEnv, l.agyDir)
		}
	}
	return core.Launch{}, err
}

// NewForSource starts a fresh session in dir for the given harness source
// ("agy" launches agy; any other source launches claude).
func (l *Launcher) NewForSource(dir, source string) (core.Launch, error) {
	if source == "agy" {
		return l.buildAgy(dir, nil)
	}
	return l.buildClaude(dir, nil)
}

// DetectTabTarget returns a human-readable description of the tmux window or
// native terminal tab target that ModeTab or ModeAuto uses in this environment,
// or "" when none is available.
func (l *Launcher) DetectTabTarget() string {
	if l.getenv("TMUX") != "" {
		if _, err := l.runner.LookPath("tmux"); err == nil {
			return "tmux window"
		}
	}
	if sp, ok := l.detectNativeTab(); ok {
		return sp.label
	}
	return ""
}

// Focus finds the tmux pane whose process tree contains the session's process
// and returns the tmux command that switches to it. ok is false when the
// session is not running, we are not inside tmux, or no pane owns it.
func (l *Launcher) Focus(s core.Session) (core.Launch, bool) {
	if s.Live == nil || s.Live.PID <= 0 || l.getenv("TMUX") == "" {
		return core.Launch{}, false
	}
	tmux, err := l.runner.LookPath("tmux")
	if err != nil {
		return core.Launch{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), focusTimeout)
	defer cancel()
	out, err := l.runner.Output(ctx, tmux, "list-panes", "-a", "-F", paneFormat)
	if err != nil {
		return core.Launch{}, false
	}
	p, ok := l.paneOf(s.Live.PID, parsePanes(string(out)))
	if !ok {
		return core.Launch{}, false
	}
	// A lone ";" argument separates tmux commands, as `\;` does in a shell.
	cmd := exec.Command(tmux,
		"switch-client", "-t", p.session, ";",
		"select-window", "-t", p.window, ";",
		"select-pane", "-t", p.pane)
	return core.Launch{Cmd: cmd, Detached: true}, true
}

func (l *Launcher) buildClaude(dir string, claudeArgs []string) (core.Launch, error) {
	if err := checkDir(dir); err != nil {
		return core.Launch{}, err
	}
	claude, err := l.findClaude()
	if err != nil {
		return core.Launch{}, err
	}
	return l.build(dir, claude, claudeArgs, configDirEnv, l.claudeDir)
}

func (l *Launcher) buildAgy(dir string, agyArgs []string) (core.Launch, error) {
	if err := checkDir(dir); err != nil {
		return core.Launch{}, err
	}
	agyBin, err := l.findAgy()
	if err != nil {
		return core.Launch{}, err
	}
	return l.build(dir, agyBin, agyArgs, agyDirEnv, l.agyDir)
}

// build checks everything a launch needs and returns the command.
func (l *Launcher) build(dir, bin string, args []string, envKey, envVal string) (core.Launch, error) {
	if err := checkDir(dir); err != nil {
		return core.Launch{}, err
	}
	inTmux := l.getenv("TMUX") != ""
	switch l.mode {
	case ModeAuto:
		if inTmux {
			return l.buildTmux(ModeTmuxWindow, dir, bin, args, envKey, envVal)
		}
		if sp, ok := l.detectNativeTab(); ok {
			return sp.launch(dir, bin, args, envKey, envVal), nil
		}
		return l.buildSuspend(dir, bin, args, envKey, envVal), nil
	case ModeTab:
		if inTmux {
			return l.buildTmux(ModeTmuxWindow, dir, bin, args, envKey, envVal)
		}
		if sp, ok := l.detectNativeTab(); ok {
			return sp.launch(dir, bin, args, envKey, envVal), nil
		}
		return core.Launch{}, fmt.Errorf("%w: not inside tmux, Windows Terminal, WezTerm, Kitty or a supported GUI terminal; use auto or suspend",
			ErrTabUnsupported)
	case ModeSuspend:
		return l.buildSuspend(dir, bin, args, envKey, envVal), nil
	case ModeTmuxWindow, ModeTmuxSplit:
		if !inTmux {
			return core.Launch{}, fmt.Errorf("%w: mode %q only works inside tmux ($TMUX is not set); "+
				"change [resume] mode in the config file", ErrTmuxNotFound, l.mode)
		}
		return l.buildTmux(l.mode, dir, bin, args, envKey, envVal)
	default:
		return core.Launch{}, fmt.Errorf("%w %q: use auto, tab, suspend, tmux-window or tmux-split", ErrBadMode, l.mode)
	}
}

func (l *Launcher) buildSuspend(dir, bin string, args []string, envKey, envVal string) core.Launch {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	if envKey != "" && envVal != "" {
		// The child inherits ccdeck's environment, with the tool directory
		// set last so it wins over any earlier value.
		cmd.Env = append(l.environ(), envKey+"="+envVal)
	}
	return core.Launch{Cmd: cmd}
}

func (l *Launcher) buildTmux(mode Mode, dir, bin string, args []string, envKey, envVal string) (core.Launch, error) {
	tmux, err := l.runner.LookPath("tmux")
	if err != nil {
		return core.Launch{}, fmt.Errorf("%w: mode %q needs tmux on PATH: %w", ErrTmuxNotFound, mode, err)
	}
	sub := "new-window"
	if mode == ModeTmuxSplit {
		sub = "split-window"
	}
	argv := []string{sub, "-c", dir}
	if envKey != "" && envVal != "" {
		// A tmux window gets the tmux server's environment, not ours, so
		// the tool directory has to be passed explicitly (tmux 3.0+).
		argv = append(argv, "-e", envKey+"="+envVal)
	}
	argv = append(argv, bin)
	argv = append(argv, args...)
	return core.Launch{Cmd: exec.Command(tmux, argv...), Detached: true}, nil
}

type tabSpawner struct {
	label string
	exe   string
	argv  func(dir, bin string, args []string, envKey, envVal string) []string
}

func (s tabSpawner) launch(dir, bin string, args []string, envKey, envVal string) core.Launch {
	return core.Launch{
		Cmd:      exec.Command(s.exe, s.argv(dir, bin, args, envKey, envVal)...),
		Detached: true,
	}
}

func (l *Launcher) detectNativeTab() (tabSpawner, bool) {
	if l.getenv("WT_SESSION") != "" {
		if wtExe, err := l.runner.LookPath("wt.exe"); err == nil {
			if wslExe, err := l.runner.LookPath("wsl.exe"); err == nil {
				distro := l.getenv("WSL_DISTRO_NAME")
				return tabSpawner{
					label: "Windows Terminal tab",
					exe:   wtExe,
					argv: func(dir, bin string, args []string, envKey, envVal string) []string {
						argv := []string{"-w", "0", "new-tab", "--", wslExe}
						if distro != "" {
							argv = append(argv, "-d", distro)
						}
						argv = append(argv, "--cd", dir, "--exec")
						argv = l.appendEnvCmd(argv, bin, args, envKey, envVal)
						for i, a := range argv {
							argv[i] = escapeWTArg(a)
						}
						return argv
					},
				}, true
			}
		}
	}

	if l.getenv("WEZTERM_PANE") != "" {
		if wezExe, err := l.runner.LookPath("wezterm"); err == nil {
			return tabSpawner{
				label: "WezTerm tab",
				exe:   wezExe,
				argv: func(dir, bin string, args []string, envKey, envVal string) []string {
					return l.appendEnvCmd([]string{"cli", "spawn", "--cwd", dir, "--"}, bin, args, envKey, envVal)
				},
			}, true
		}
	}

	if l.getenv("KITTY_LISTEN_ON") != "" {
		if kittyExe, err := l.runner.LookPath("kitty"); err == nil {
			return tabSpawner{
				label: "Kitty tab",
				exe:   kittyExe,
				argv: func(dir, bin string, args []string, envKey, envVal string) []string {
					argv := []string{"@", "launch", "--type=tab", "--cwd=" + dir}
					if envKey != "" && envVal != "" {
						argv = append(argv, "--env", envKey+"="+envVal)
					}
					argv = append(argv, bin)
					return append(argv, args...)
				},
			}, true
		}
	}

	if l.getenv("DISPLAY") != "" || l.getenv("WAYLAND_DISPLAY") != "" {
		guiTerminals := []struct {
			bin    string
			label  string
			prefix func(dir string) []string
		}{
			{
				bin:    "gnome-terminal",
				label:  "gnome-terminal tab",
				prefix: func(dir string) []string { return []string{"--tab", "--working-directory=" + dir, "--"} },
			},
			{
				bin:    "konsole",
				label:  "konsole tab",
				prefix: func(dir string) []string { return []string{"--new-tab", "--workdir", dir, "-e"} },
			},
			{
				bin:    "xfce4-terminal",
				label:  "xfce4-terminal tab",
				prefix: func(dir string) []string { return []string{"--tab", "--working-directory=" + dir, "-x"} },
			},
		}
		for _, gt := range guiTerminals {
			if exe, err := l.runner.LookPath(gt.bin); err == nil {
				prefix := gt.prefix
				return tabSpawner{
					label: gt.label,
					exe:   exe,
					argv: func(dir, bin string, args []string, envKey, envVal string) []string {
						return l.appendEnvCmd(prefix(dir), bin, args, envKey, envVal)
					},
				}, true
			}
		}
	}

	return tabSpawner{}, false
}

func (l *Launcher) appendEnvCmd(argv []string, bin string, args []string, envKey, envVal string) []string {
	if envKey != "" && envVal != "" {
		argv = append(argv, l.findEnv(), envKey+"="+envVal)
	}
	argv = append(argv, bin)
	return append(argv, args...)
}

func (l *Launcher) findEnv() string {
	if p, err := l.runner.LookPath("env"); err == nil {
		return p
	}
	return "/usr/bin/env"
}

// escapeWTArg escapes semicolons because Windows Terminal splits unescaped
// ";" arguments into separate subcommands.
func escapeWTArg(s string) string {
	return strings.ReplaceAll(s, ";", `\;`)
}

// findClaude resolves the claude binary to an absolute path, so the command
// does not depend on the working directory it later runs in.
func (l *Launcher) findClaude() (string, error) {
	return l.findBin(l.claude, ErrClaudeNotFound, "install Claude Code or set [resume] claude in the config file")
}

// findAgy resolves the agy binary to an absolute path.
func (l *Launcher) findAgy() (string, error) {
	return l.findBin(l.agy, ErrAgyNotFound, "install agy or set [resume] agy in the config file")
}

func (l *Launcher) findBin(bin string, notFound error, hint string) (string, error) {
	path, err := l.runner.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("%w: %q is not on PATH; %s", notFound, bin, hint)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%w: %q: %w", notFound, bin, err)
	}
	return abs, nil
}

func checkDir(dir string) error {
	if dir == "" {
		return fmt.Errorf("%w: the session has no recorded project directory", ErrNoProjectDir)
	}
	info, err := os.Stat(dir)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %s no longer exists or cannot be read (%w)", ErrNoProjectDir, dir, err)
	case !info.IsDir():
		return fmt.Errorf("%w: %s is not a directory", ErrNoProjectDir, dir)
	}
	return nil
}

// pane is a tmux pane, identified by tmux's own ids.
type pane struct{ session, window, pane string }

// paneFormat makes list-panes print the pane's process id and its tmux ids,
// space separated. The ids look like "$1", "@2" and "%3" and never contain
// spaces.
const paneFormat = "#{pane_pid} #{session_id} #{window_id} #{pane_id}"

// parsePanes reads list-panes output into panes by the pid of their process.
func parsePanes(out string) map[int]pane {
	panes := make(map[int]pane)
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 4 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		panes[pid] = pane{session: f[1], window: f[2], pane: f[3]}
	}
	return panes
}

// paneOf walks from pid up through its parents and returns the first pane
// whose process it meets.
func (l *Launcher) paneOf(pid int, panes map[int]pane) (pane, bool) {
	for range maxDepth {
		if p, ok := panes[pid]; ok {
			return p, true
		}
		parent, err := l.procs.Parent(pid)
		if err != nil || parent <= 1 || parent == pid {
			return pane{}, false
		}
		pid = parent
	}
	return pane{}, false
}

func label(s core.Session) string {
	if s.Title != "" {
		return fmt.Sprintf("session %q", s.Title)
	}
	return "session " + s.ID
}

func orUnknown(dir string) string {
	if dir == "" {
		return "an unknown directory"
	}
	return dir
}
