package launch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DanielTso/ccdeck/internal/core"
)

// fakeRunner resolves a fixed set of binaries and answers tmux list-panes
// from a canned reply. It records every Output call.
type fakeRunner struct {
	bins    map[string]string // name to resolved path
	panes   string
	outErr  error
	outputs [][]string // name followed by args of each Output call
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	if p, ok := f.bins[file]; ok {
		return p, nil
	}
	return "", fmt.Errorf("%s: executable file not found in $PATH", file)
}

func (f *fakeRunner) Output(_ context.Context, name string, args ...string) ([]byte, error) {
	f.outputs = append(f.outputs, append([]string{name}, args...))
	return []byte(f.panes), f.outErr
}

// fakeProcs is a process tree: pid to parent pid.
type fakeProcs map[int]int

func (f fakeProcs) Parent(pid int) (int, error) {
	if p, ok := f[pid]; ok {
		return p, nil
	}
	return 0, fmt.Errorf("no process %d", pid)
}

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

var (
	inTmux = map[string]string{"TMUX": "/tmp/tmux-1000/default,1234,0"}
	noTmux = map[string]string{}
)

func newFakeRunner() *fakeRunner {
	return &fakeRunner{bins: map[string]string{
		"claude": "/usr/local/bin/claude",
		"agy":    "/usr/local/bin/agy",
		"tmux":   "/usr/bin/tmux",
	}}
}

func TestResumeAndNewBuildCommands(t *testing.T) {
	dir := t.TempDir()
	const claude = "/usr/local/bin/claude"
	const tmux = "/usr/bin/tmux"
	tests := []struct {
		name     string
		mode     Mode
		env      map[string]string
		fork     bool
		new      bool
		wantArgs []string
		wantDir  string
		detached bool
	}{
		{"suspend resume", ModeSuspend, noTmux, false, false,
			[]string{claude, "--resume", "abc-123"}, dir, false},
		{"suspend fork", ModeSuspend, noTmux, true, false,
			[]string{claude, "--resume", "abc-123", "--fork-session"}, dir, false},
		{"suspend new", ModeSuspend, noTmux, false, true,
			[]string{claude}, dir, false},
		{"suspend ignores tmux", ModeSuspend, inTmux, false, false,
			[]string{claude, "--resume", "abc-123"}, dir, false},
		{"auto outside tmux suspends", ModeAuto, noTmux, false, false,
			[]string{claude, "--resume", "abc-123"}, dir, false},
		{"empty mode is auto", "", noTmux, false, false,
			[]string{claude, "--resume", "abc-123"}, dir, false},
		{"auto inside tmux opens a window", ModeAuto, inTmux, false, false,
			[]string{tmux, "new-window", "-c", dir, claude, "--resume", "abc-123"}, "", true},
		{"tmux window fork", ModeTmuxWindow, inTmux, true, false,
			[]string{tmux, "new-window", "-c", dir, claude, "--resume", "abc-123", "--fork-session"}, "", true},
		{"tmux window new", ModeTmuxWindow, inTmux, false, true,
			[]string{tmux, "new-window", "-c", dir, claude}, "", true},
		{"tmux split resume", ModeTmuxSplit, inTmux, false, false,
			[]string{tmux, "split-window", "-c", dir, claude, "--resume", "abc-123"}, "", true},
		{"tmux split new", ModeTmuxSplit, inTmux, false, true,
			[]string{tmux, "split-window", "-c", dir, claude}, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner()
			l := New(Options{Mode: tt.mode, Runner: r, Getenv: env(tt.env)})
			var got core.Launch
			var err error
			if tt.new {
				got, err = l.New(dir)
			} else {
				got, err = l.Resume(core.Session{ID: "abc-123", ProjectDir: dir}, tt.fork)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Cmd.Args, tt.wantArgs) {
				t.Errorf("args = %q\nwant   %q", got.Cmd.Args, tt.wantArgs)
			}
			if got.Cmd.Path != tt.wantArgs[0] {
				t.Errorf("path = %q, want %q", got.Cmd.Path, tt.wantArgs[0])
			}
			if got.Cmd.Dir != tt.wantDir {
				t.Errorf("dir = %q, want %q", got.Cmd.Dir, tt.wantDir)
			}
			if got.Detached != tt.detached {
				t.Errorf("detached = %v, want %v", got.Detached, tt.detached)
			}
			if got.Cmd.Process != nil {
				t.Error("the command was started")
			}
			if len(r.outputs) != 0 {
				t.Errorf("building ran %v; only Focus may run a query", r.outputs)
			}
		})
	}
}

func TestCustomClaudeBinary(t *testing.T) {
	dir := t.TempDir()
	r := newFakeRunner()
	r.bins["my-claude"] = "/opt/claude/bin/my-claude"
	l := New(Options{Mode: ModeSuspend, Claude: "my-claude", Runner: r, Getenv: env(noTmux)})
	got, err := l.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Cmd.Path != "/opt/claude/bin/my-claude" {
		t.Errorf("path = %q", got.Cmd.Path)
	}
}

func TestRelativeClaudePathBecomesAbsolute(t *testing.T) {
	dir := t.TempDir()
	r := &fakeRunner{bins: map[string]string{"./bin/claude": "./bin/claude"}}
	l := New(Options{Mode: ModeSuspend, Claude: "./bin/claude", Runner: r, Getenv: env(noTmux)})
	got, err := l.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got.Cmd.Path) {
		t.Errorf("path %q is not absolute; it would resolve against the project directory", got.Cmd.Path)
	}
}

func TestRefusals(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "afile")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "gone")
	live := &core.Live{PID: 4242, Status: core.StatusIdle}

	tests := []struct {
		name    string
		mode    Mode
		env     map[string]string
		bins    []string // binaries that exist
		session core.Session
		new     string // when set, call New with this dir instead of Resume
		isNew   bool
		want    error
		contain string // substring of the message that helps the user
	}{
		{name: "live session", mode: ModeSuspend, bins: []string{"claude"},
			session: core.Session{ID: "s1", Title: "fix tests", ProjectDir: dir, Live: live},
			want:    ErrLive, contain: "pid 4242"},
		{name: "live beats a missing directory", mode: ModeSuspend, bins: []string{"claude"},
			session: core.Session{ID: "s1", ProjectDir: missing, Live: live}, want: ErrLive},
		{name: "no project dir", mode: ModeSuspend, bins: []string{"claude"},
			session: core.Session{ID: "s1"}, want: ErrNoProjectDir, contain: "no recorded project directory"},
		{name: "project dir gone", mode: ModeSuspend, bins: []string{"claude"},
			session: core.Session{ID: "s1", ProjectDir: missing}, want: ErrNoProjectDir, contain: missing},
		{name: "project dir is a file", mode: ModeSuspend, bins: []string{"claude"},
			session: core.Session{ID: "s1", ProjectDir: file}, want: ErrNoProjectDir, contain: "not a directory"},
		{name: "claude missing", mode: ModeSuspend,
			session: core.Session{ID: "s1", ProjectDir: dir}, want: ErrClaudeNotFound, contain: "[resume] claude"},
		{name: "new: empty dir", mode: ModeSuspend, bins: []string{"claude"}, isNew: true,
			want: ErrNoProjectDir},
		{name: "new: dir gone", mode: ModeSuspend, bins: []string{"claude"}, isNew: true, new: missing,
			want: ErrNoProjectDir},
		{name: "new: claude missing", mode: ModeSuspend, isNew: true, new: dir,
			want: ErrClaudeNotFound},
		{name: "empty session id", mode: ModeSuspend, bins: []string{"claude"},
			session: core.Session{ProjectDir: dir}},
		{name: "session id that looks like a flag", mode: ModeSuspend, bins: []string{"claude"},
			session: core.Session{ID: "--dangerous", ProjectDir: dir}},
		{name: "tmux mode outside tmux", mode: ModeTmuxWindow, env: noTmux, bins: []string{"claude", "tmux"},
			session: core.Session{ID: "s1", ProjectDir: dir}, want: ErrTmuxNotFound, contain: "inside tmux"},
		{name: "tmux binary missing", mode: ModeTmuxSplit, env: inTmux, bins: []string{"claude"},
			session: core.Session{ID: "s1", ProjectDir: dir}, want: ErrTmuxNotFound},
		{name: "auto in tmux without tmux binary", mode: ModeAuto, env: inTmux, bins: []string{"claude"},
			session: core.Session{ID: "s1", ProjectDir: dir}, want: ErrTmuxNotFound},
		{name: "unknown mode", mode: "sideways", bins: []string{"claude"},
			session: core.Session{ID: "s1", ProjectDir: dir}, want: ErrBadMode, contain: "sideways"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRunner{bins: map[string]string{}}
			for _, b := range tt.bins {
				r.bins[b] = "/bin/" + b
			}
			l := New(Options{Mode: tt.mode, Runner: r, Getenv: env(tt.env)})
			var err error
			if tt.isNew {
				_, err = l.New(tt.new)
			} else {
				_, err = l.Resume(tt.session, false)
			}
			if err == nil {
				t.Fatal("want an error")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("error %q is not %v", err, tt.want)
			}
			if tt.contain != "" && !strings.Contains(err.Error(), tt.contain) {
				t.Errorf("error %q does not mention %q", err, tt.contain)
			}
		})
	}
}

func TestFocus(t *testing.T) {
	const tmux = "/usr/bin/tmux"
	// Two panes: a shell (pid 100) that started claude (pid 140) through a
	// wrapper (pid 120), and a second shell (pid 200) with nothing of ours.
	panes := "100 $1 @2 %3\n200 $1 @4 %5\n"
	tree := fakeProcs{140: 120, 120: 100, 100: 90, 90: 1, 200: 90}
	live := func(pid int) core.Session {
		return core.Session{ID: "s1", Live: &core.Live{PID: pid}}
	}
	wantCmd := []string{tmux,
		"switch-client", "-t", "$1", ";",
		"select-window", "-t", "@2", ";",
		"select-pane", "-t", "%3"}

	tests := []struct {
		name    string
		session core.Session
		env     map[string]string
		runner  func(*fakeRunner)
		procs   Procs
		want    []string // nil means ok is false
	}{
		{name: "grandchild of the pane process", session: live(140), env: inTmux, procs: tree, want: wantCmd},
		{name: "the pane process itself", session: live(100), env: inTmux, procs: tree, want: wantCmd},
		{name: "other pane", session: live(200), env: inTmux, procs: tree, want: []string{tmux,
			"switch-client", "-t", "$1", ";", "select-window", "-t", "@4", ";", "select-pane", "-t", "%5"}},
		{name: "innermost pane wins", session: live(140), env: inTmux,
			runner: func(r *fakeRunner) { r.panes = "100 $1 @2 %3\n120 $9 @8 %7\n" },
			procs:  tree, want: []string{tmux,
				"switch-client", "-t", "$9", ";", "select-window", "-t", "@8", ";", "select-pane", "-t", "%7"}},
		{name: "not in tmux", session: live(140), env: noTmux, procs: tree},
		{name: "not live", session: core.Session{ID: "s1"}, env: inTmux, procs: tree},
		{name: "no pid", session: live(0), env: inTmux, procs: tree},
		{name: "no pane owns it", session: live(140), env: inTmux,
			runner: func(r *fakeRunner) { r.panes = "300 $1 @2 %3\n" }, procs: tree},
		{name: "tmux query fails", session: live(140), env: inTmux,
			runner: func(r *fakeRunner) { r.outErr = errors.New("no server running") }, procs: tree},
		{name: "tmux not installed", session: live(140), env: inTmux,
			runner: func(r *fakeRunner) { delete(r.bins, "tmux") }, procs: tree},
		{name: "process vanished", session: live(999), env: inTmux, procs: tree},
		{name: "garbage in the listing", session: live(140), env: inTmux,
			runner: func(r *fakeRunner) { r.panes = "\nnot a pane\nx $1 @2 %3\n100 $1 @2 %3 extra\n" }, procs: tree},
		{name: "process loop", session: live(1), env: inTmux, procs: fakeProcs{1: 2, 2: 3, 3: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner()
			r.panes = panes
			if tt.runner != nil {
				tt.runner(r)
			}
			l := New(Options{Runner: r, Procs: tt.procs, Getenv: env(tt.env)})
			got, ok := l.Focus(tt.session)
			if ok != (tt.want != nil) {
				t.Fatalf("ok = %v, want %v", ok, tt.want != nil)
			}
			if !ok {
				return
			}
			if !reflect.DeepEqual(got.Cmd.Args, tt.want) {
				t.Errorf("args = %q\nwant   %q", got.Cmd.Args, tt.want)
			}
			if !got.Detached {
				t.Error("focus must be detached")
			}
			if got.Cmd.Process != nil {
				t.Error("the command was started")
			}
			wantQuery := [][]string{{tmux, "list-panes", "-a", "-F", paneFormat}}
			if !reflect.DeepEqual(r.outputs, wantQuery) {
				t.Errorf("queries = %q, want %q", r.outputs, wantQuery)
			}
		})
	}
}

func TestFocusStopsAtDepthLimit(t *testing.T) {
	// A chain longer than maxDepth that would reach a pane only at its end.
	tree := fakeProcs{}
	for pid := 1000; pid < 1000+maxDepth+10; pid++ {
		tree[pid] = pid + 1
	}
	r := newFakeRunner()
	r.panes = fmt.Sprintf("%d $1 @2 %%3\n", 1000+maxDepth+5)
	l := New(Options{Runner: r, Procs: tree, Getenv: env(inTmux)})
	if _, ok := l.Focus(core.Session{Live: &core.Live{PID: 1000}}); ok {
		t.Error("walked past the depth limit")
	}
}

func TestParentFromStat(t *testing.T) {
	tests := []struct {
		name    string
		stat    string
		want    int
		wantErr bool
	}{
		{"plain", "1234 (claude) S 77 1234 1234 0 -1 4194560", 77, false},
		{"name with spaces", "1234 (my claude proc) S 88 1 1 0", 88, false},
		{"name with parentheses", "1234 (a (b) c) R 99 1 1 0", 99, false},
		{"name that looks like a stat line", "1234 (x) S 5 1 1 0) S 6 7", 6, false},
		{"name ending in a paren and space", "1234 (evil) ) Z 12 1 1", 12, false},
		{"trailing newline", "1234 (c) S 3\n", 3, false},
		{"no parenthesis", "1234 claude S 77", 0, true},
		{"truncated", "1234 (c) S", 0, true},
		{"nothing after the name", "1234 (c)", 0, true},
		{"ppid not a number", "1234 (c) S x 1", 0, true},
		{"empty", "", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parentFromStat(tt.stat)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("ppid = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestProcFSAndFocusWithAwkwardCommandNames(t *testing.T) {
	root := t.TempDir()
	stat := func(pid int, comm string, ppid int) {
		t.Helper()
		dir := filepath.Join(root, fmt.Sprint(pid))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		line := fmt.Sprintf("%d (%s) S %d %d 0 0 -1 4194560 100 0\n", pid, comm, ppid, pid)
		if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// pane shell <- "node (worker) 2" <- "claude) S 1 (x"
	stat(500, "bash", 1)
	stat(510, "node (worker) 2", 500)
	stat(520, "claude) S 1 (x", 510)

	p := procFS{root: root}
	if got, err := p.Parent(520); err != nil || got != 510 {
		t.Fatalf("Parent(520) = %d, %v; want 510", got, err)
	}
	if _, err := p.Parent(999); err == nil {
		t.Error("Parent of a missing process should fail")
	}

	r := newFakeRunner()
	r.panes = "500 $1 @2 %3\n"
	l := New(Options{Runner: r, Procs: p, Getenv: env(inTmux)})
	got, ok := l.Focus(core.Session{ID: "s", Live: &core.Live{PID: 520}})
	if !ok {
		t.Fatal("pane not found through awkward command names")
	}
	if got.Cmd.Args[len(got.Cmd.Args)-1] != "%3" {
		t.Errorf("args = %q", got.Cmd.Args)
	}
}

func TestClaudeDirReachesClaude(t *testing.T) {
	dir := t.TempDir()
	const claudeDir = "/srv/alt-claude"
	const tmux = "/usr/bin/tmux"
	const claude = "/usr/local/bin/claude"
	environ := func() []string { return []string{"HOME=/home/u", "CLAUDE_CONFIG_DIR=/stale"} }

	t.Run("suspend sets the variable last", func(t *testing.T) {
		l := New(Options{Mode: ModeSuspend, Runner: newFakeRunner(), Getenv: env(noTmux),
			ClaudeDir: claudeDir, Environ: environ})
		for _, build := range []func() (core.Launch, error){
			func() (core.Launch, error) { return l.Resume(core.Session{ID: "abc-123", ProjectDir: dir}, false) },
			func() (core.Launch, error) { return l.Resume(core.Session{ID: "abc-123", ProjectDir: dir}, true) },
			func() (core.Launch, error) { return l.New(dir) },
		} {
			got, err := build()
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"HOME=/home/u", "CLAUDE_CONFIG_DIR=/stale", "CLAUDE_CONFIG_DIR=" + claudeDir}
			if !reflect.DeepEqual(got.Cmd.Env, want) {
				t.Errorf("env = %q, want %q", got.Cmd.Env, want)
			}
		}
	})
	t.Run("tmux passes it with -e", func(t *testing.T) {
		for _, mode := range []Mode{ModeTmuxWindow, ModeTmuxSplit, ModeAuto} {
			l := New(Options{Mode: mode, Runner: newFakeRunner(), Getenv: env(inTmux),
				ClaudeDir: claudeDir, Environ: environ})
			got, err := l.Resume(core.Session{ID: "abc-123", ProjectDir: dir}, false)
			if err != nil {
				t.Fatal(err)
			}
			sub := "new-window"
			if mode == ModeTmuxSplit {
				sub = "split-window"
			}
			want := []string{tmux, sub, "-c", dir, "-e", "CLAUDE_CONFIG_DIR=" + claudeDir, claude, "--resume", "abc-123"}
			if !reflect.DeepEqual(got.Cmd.Args, want) {
				t.Errorf("%s: args = %q\nwant %q", mode, got.Cmd.Args, want)
			}
		}
	})
	t.Run("default directory leaves the environment alone", func(t *testing.T) {
		l := New(Options{Mode: ModeSuspend, Runner: newFakeRunner(), Getenv: env(noTmux), Environ: environ})
		got, err := l.New(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got.Cmd.Env != nil {
			t.Errorf("env = %q, want nil (inherit)", got.Cmd.Env)
		}
	})
}

func TestAgyResume(t *testing.T) {
	dir := t.TempDir()
	const agy = "/usr/local/bin/agy"
	const tmux = "/usr/bin/tmux"
	sess := core.Session{ID: "agy-123", Source: "agy", ProjectDir: dir}

	t.Run("builds commands across modes", func(t *testing.T) {
		tests := []struct {
			name     string
			mode     Mode
			env      map[string]string
			wantArgs []string
			wantDir  string
			detached bool
		}{
			{"suspend", ModeSuspend, noTmux, []string{agy, "--resume", "agy-123"}, dir, false},
			{"tmux-window", ModeTmuxWindow, inTmux, []string{tmux, "new-window", "-c", dir, agy, "--resume", "agy-123"}, "", true},
			{"tmux-split", ModeTmuxSplit, inTmux, []string{tmux, "split-window", "-c", dir, agy, "--resume", "agy-123"}, "", true},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				l := New(Options{Mode: tt.mode, Runner: newFakeRunner(), Getenv: env(tt.env)})
				got, err := l.Resume(sess, false)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got.Cmd.Args, tt.wantArgs) {
					t.Errorf("args = %q\nwant   %q", got.Cmd.Args, tt.wantArgs)
				}
				if got.Cmd.Dir != tt.wantDir {
					t.Errorf("dir = %q, want %q", got.Cmd.Dir, tt.wantDir)
				}
				if got.Detached != tt.detached {
					t.Errorf("detached = %v, want %v", got.Detached, tt.detached)
				}
			})
		}
	})

	t.Run("fork is rejected with ErrUnsupportedFork", func(t *testing.T) {
		l := New(Options{Mode: ModeSuspend, Runner: newFakeRunner(), Getenv: env(noTmux)})
		_, err := l.Resume(sess, true)
		if !errors.Is(err, ErrUnsupportedFork) {
			t.Fatalf("err = %v, want ErrUnsupportedFork", err)
		}
	})

	t.Run("missing agy binary returns ErrAgyNotFound", func(t *testing.T) {
		r := newFakeRunner()
		delete(r.bins, "agy")
		l := New(Options{Mode: ModeSuspend, Runner: r, Getenv: env(noTmux)})
		_, err := l.Resume(sess, false)
		if !errors.Is(err, ErrAgyNotFound) {
			t.Fatalf("err = %v, want ErrAgyNotFound", err)
		}
		if !strings.Contains(err.Error(), "[resume] agy") {
			t.Errorf("err %q does not mention [resume] agy", err)
		}
	})

	t.Run("custom agy binary", func(t *testing.T) {
		r := newFakeRunner()
		r.bins["my-agy"] = "/opt/agy/bin/my-agy"
		l := New(Options{Mode: ModeSuspend, Agy: "my-agy", Runner: r, Getenv: env(noTmux)})
		got, err := l.Resume(sess, false)
		if err != nil {
			t.Fatal(err)
		}
		if got.Cmd.Path != "/opt/agy/bin/my-agy" {
			t.Errorf("path = %q, want /opt/agy/bin/my-agy", got.Cmd.Path)
		}
	})

	t.Run("AgyDir sets ANTIGRAVITY_CLI_DIR", func(t *testing.T) {
		const agyDir = "/srv/alt-agy"
		environ := func() []string { return []string{"HOME=/home/u", "ANTIGRAVITY_CLI_DIR=/stale"} }

		lSus := New(Options{Mode: ModeSuspend, Runner: newFakeRunner(), Getenv: env(noTmux), AgyDir: agyDir, Environ: environ})
		gotSus, err := lSus.Resume(sess, false)
		if err != nil {
			t.Fatal(err)
		}
		wantEnv := []string{"HOME=/home/u", "ANTIGRAVITY_CLI_DIR=/stale", "ANTIGRAVITY_CLI_DIR=" + agyDir}
		if !reflect.DeepEqual(gotSus.Cmd.Env, wantEnv) {
			t.Errorf("suspend env = %q, want %q", gotSus.Cmd.Env, wantEnv)
		}

		for _, mode := range []Mode{ModeTmuxWindow, ModeTmuxSplit} {
			lTmux := New(Options{Mode: mode, Runner: newFakeRunner(), Getenv: env(inTmux), AgyDir: agyDir, Environ: environ})
			gotTmux, err := lTmux.Resume(sess, false)
			if err != nil {
				t.Fatal(err)
			}
			sub := "new-window"
			if mode == ModeTmuxSplit {
				sub = "split-window"
			}
			wantArgs := []string{tmux, sub, "-c", dir, "-e", "ANTIGRAVITY_CLI_DIR=" + agyDir, agy, "--resume", "agy-123"}
			if !reflect.DeepEqual(gotTmux.Cmd.Args, wantArgs) {
				t.Errorf("%s args = %q\nwant %q", mode, gotTmux.Cmd.Args, wantArgs)
			}
		}

		lDefault := New(Options{Mode: ModeSuspend, Runner: newFakeRunner(), Getenv: env(noTmux), Environ: environ})
		gotDefault, err := lDefault.Resume(sess, false)
		if err != nil {
			t.Fatal(err)
		}
		if gotDefault.Cmd.Env != nil {
			t.Errorf("default env = %q, want nil", gotDefault.Cmd.Env)
		}
	})
}

func TestModeTabAndAutoNativeTabs(t *testing.T) {
	dir := t.TempDir()
	const claude = "/usr/local/bin/claude"
	const tmux = "/usr/bin/tmux"
	const wt = "/mnt/c/Windows/wt.exe"
	const wsl = "/mnt/c/Windows/wsl.exe"
	const wezterm = "/usr/bin/wezterm"
	const kitty = "/usr/bin/kitty"
	const gnomeTerm = "/usr/bin/gnome-terminal"
	const konsole = "/usr/bin/konsole"
	const xfceTerm = "/usr/bin/xfce4-terminal"
	const envBin = "/usr/bin/env"

	tests := []struct {
		name      string
		env       map[string]string
		extraBins map[string]string
		claudeDir string
		wantArgs  []string
	}{
		{
			name:     "tmux",
			env:      inTmux,
			wantArgs: []string{tmux, "new-window", "-c", dir, claude, "--resume", "s1"},
		},
		{
			name:      "windows terminal with distro",
			env:       map[string]string{"WT_SESSION": "1", "WSL_DISTRO_NAME": "Ubuntu-24.04"},
			extraBins: map[string]string{"wt.exe": wt, "wsl.exe": wsl},
			wantArgs:  []string{wt, "-w", "0", "new-tab", "--", wsl, "-d", "Ubuntu-24.04", "--cd", dir, "--exec", claude, "--resume", "s1"},
		},
		{
			name:      "windows terminal without distro and with claudeDir",
			env:       map[string]string{"WT_SESSION": "1"},
			extraBins: map[string]string{"wt.exe": wt, "wsl.exe": wsl},
			claudeDir: "/srv/claude",
			wantArgs:  []string{wt, "-w", "0", "new-tab", "--", wsl, "--cd", dir, "--exec", "/usr/bin/env", "CLAUDE_CONFIG_DIR=/srv/claude", claude, "--resume", "s1"},
		},
		{
			name:      "windows terminal with env on LookPath and semicolon in claudeDir",
			env:       map[string]string{"WT_SESSION": "1"},
			extraBins: map[string]string{"wt.exe": wt, "wsl.exe": wsl, "env": "/bin/env"},
			claudeDir: "/srv/claude;split-pane",
			wantArgs:  []string{wt, "-w", "0", "new-tab", "--", wsl, "--cd", dir, "--exec", "/bin/env", `CLAUDE_CONFIG_DIR=/srv/claude\;split-pane`, claude, "--resume", "s1"},
		},
		{
			name:      "wezterm without env on LookPath falls back to /usr/bin/env",
			env:       map[string]string{"WEZTERM_PANE": "0"},
			extraBins: map[string]string{"wezterm": wezterm},
			claudeDir: "/srv/claude",
			wantArgs:  []string{wezterm, "cli", "spawn", "--cwd", dir, "--", "/usr/bin/env", "CLAUDE_CONFIG_DIR=/srv/claude", claude, "--resume", "s1"},
		},
		{
			name:      "wezterm with env on LookPath",
			env:       map[string]string{"WEZTERM_PANE": "0"},
			extraBins: map[string]string{"wezterm": wezterm, "env": "/bin/env"},
			claudeDir: "/srv/claude",
			wantArgs:  []string{wezterm, "cli", "spawn", "--cwd", dir, "--", "/bin/env", "CLAUDE_CONFIG_DIR=/srv/claude", claude, "--resume", "s1"},
		},
		{
			name:      "kitty",
			env:       map[string]string{"KITTY_LISTEN_ON": "unix:/tmp/kitty"},
			extraBins: map[string]string{"kitty": kitty},
			claudeDir: "/srv/claude",
			wantArgs:  []string{kitty, "@", "launch", "--type=tab", "--cwd=" + dir, "--env", "CLAUDE_CONFIG_DIR=/srv/claude", claude, "--resume", "s1"},
		},
		{
			name:      "gnome-terminal on DISPLAY",
			env:       map[string]string{"DISPLAY": ":0"},
			extraBins: map[string]string{"gnome-terminal": gnomeTerm, "env": envBin},
			claudeDir: "/srv/claude",
			wantArgs:  []string{gnomeTerm, "--tab", "--working-directory=" + dir, "--", envBin, "CLAUDE_CONFIG_DIR=/srv/claude", claude, "--resume", "s1"},
		},
		{
			name:      "konsole on WAYLAND_DISPLAY",
			env:       map[string]string{"WAYLAND_DISPLAY": "wayland-0"},
			extraBins: map[string]string{"konsole": konsole},
			wantArgs:  []string{konsole, "--new-tab", "--workdir", dir, "-e", claude, "--resume", "s1"},
		},
		{
			name:      "xfce4-terminal",
			env:       map[string]string{"DISPLAY": ":0"},
			extraBins: map[string]string{"xfce4-terminal": xfceTerm, "env": envBin},
			claudeDir: "/srv/claude",
			wantArgs:  []string{xfceTerm, "--tab", "--working-directory=" + dir, "-x", envBin, "CLAUDE_CONFIG_DIR=/srv/claude", claude, "--resume", "s1"},
		},
		{
			name:      "wt missing wsl.exe falls through to wezterm",
			env:       map[string]string{"WT_SESSION": "1", "WEZTERM_PANE": "0"},
			extraBins: map[string]string{"wt.exe": wt, "wezterm": wezterm},
			wantArgs:  []string{wezterm, "cli", "spawn", "--cwd", dir, "--", claude, "--resume", "s1"},
		},
	}

	for _, tt := range tests {
		for _, mode := range []Mode{ModeTab, ModeAuto} {
			t.Run(string(mode)+"/"+tt.name, func(t *testing.T) {
				r := newFakeRunner()
				for k, v := range tt.extraBins {
					r.bins[k] = v
				}
				l := New(Options{
					Mode:      mode,
					Runner:    r,
					Getenv:    env(tt.env),
					ClaudeDir: tt.claudeDir,
				})
				got, err := l.Resume(core.Session{ID: "s1", ProjectDir: dir}, false)
				if err != nil {
					t.Fatal(err)
				}
				if !got.Detached {
					t.Error("expected Detached=true")
				}
				if got.Cmd.Dir != "" {
					t.Errorf("dir = %q, want empty for detached tab command", got.Cmd.Dir)
				}
				if !reflect.DeepEqual(got.Cmd.Args, tt.wantArgs) {
					t.Errorf("args = %q\nwant   %q", got.Cmd.Args, tt.wantArgs)
				}
			})
		}
	}
}

func TestModeTabUnsupportedAndAutoFallback(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name      string
		env       map[string]string
		extraBins map[string]string
	}{
		{name: "no terminal env", env: noTmux},
		{name: "WT_SESSION without wt.exe", env: map[string]string{"WT_SESSION": "1"}},
		{name: "WEZTERM_PANE without wezterm", env: map[string]string{"WEZTERM_PANE": "1"}},
		{name: "KITTY_LISTEN_ON without kitty", env: map[string]string{"KITTY_LISTEN_ON": "unix:/tmp/k"}},
		{name: "DISPLAY without gui terminal", env: map[string]string{"DISPLAY": ":0"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner()
			for k, v := range tt.extraBins {
				r.bins[k] = v
			}

			lTab := New(Options{Mode: ModeTab, Runner: r, Getenv: env(tt.env)})
			_, err := lTab.Resume(core.Session{ID: "s1", ProjectDir: dir}, false)
			if !errors.Is(err, ErrTabUnsupported) {
				t.Fatalf("ModeTab err = %v, want ErrTabUnsupported", err)
			}

			lAuto := New(Options{Mode: ModeAuto, Runner: r, Getenv: env(tt.env)})
			got, err := lAuto.Resume(core.Session{ID: "s1", ProjectDir: dir}, false)
			if err != nil {
				t.Fatalf("ModeAuto fallback err = %v", err)
			}
			if got.Detached {
				t.Error("ModeAuto fallback should suspend (Detached=false)")
			}
			if got.Cmd.Dir != dir {
				t.Errorf("dir = %q, want %q", got.Cmd.Dir, dir)
			}
		})
	}
}

func TestMetacharactersInProjectDirStayLiteral(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my project; rm -rf /")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const claude = "/usr/local/bin/claude"

	tests := []struct {
		name      string
		env       map[string]string
		extraBins map[string]string
		wantArgs  []string
	}{
		{
			name:      "windows terminal",
			env:       map[string]string{"WT_SESSION": "1", "WSL_DISTRO_NAME": "Ubuntu"},
			extraBins: map[string]string{"wt.exe": "/mnt/c/wt.exe", "wsl.exe": "/mnt/c/wsl.exe"},
			wantArgs:  []string{"/mnt/c/wt.exe", "-w", "0", "new-tab", "--", "/mnt/c/wsl.exe", "-d", "Ubuntu", "--cd", strings.ReplaceAll(dir, ";", `\;`), "--exec", claude},
		},
		{
			name:      "wezterm",
			env:       map[string]string{"WEZTERM_PANE": "1"},
			extraBins: map[string]string{"wezterm": "/usr/bin/wezterm"},
			wantArgs:  []string{"/usr/bin/wezterm", "cli", "spawn", "--cwd", dir, "--", claude},
		},
		{
			name:      "kitty",
			env:       map[string]string{"KITTY_LISTEN_ON": "unix:/tmp/k"},
			extraBins: map[string]string{"kitty": "/usr/bin/kitty"},
			wantArgs:  []string{"/usr/bin/kitty", "@", "launch", "--type=tab", "--cwd=" + dir, claude},
		},
		{
			name:      "gnome-terminal",
			env:       map[string]string{"DISPLAY": ":0"},
			extraBins: map[string]string{"gnome-terminal": "/usr/bin/gnome-terminal"},
			wantArgs:  []string{"/usr/bin/gnome-terminal", "--tab", "--working-directory=" + dir, "--", claude},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newFakeRunner()
			for k, v := range tt.extraBins {
				r.bins[k] = v
			}
			l := New(Options{Mode: ModeTab, Runner: r, Getenv: env(tt.env)})
			got, err := l.New(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Cmd.Args, tt.wantArgs) {
				t.Errorf("args = %q\nwant   %q", got.Cmd.Args, tt.wantArgs)
			}
			for _, arg := range got.Cmd.Args {
				if arg == "sh" || arg == "-c" {
					t.Errorf("unexpected shell invocation in args %q", got.Cmd.Args)
				}
			}
			if tt.name == "windows terminal" {
				wslIdx := -1
				hasExec := false
				for i, arg := range got.Cmd.Args[1:] {
					if strings.Contains(strings.ReplaceAll(arg, `\;`, ""), ";") {
						t.Errorf("unescaped semicolon in wt.exe arg %q", arg)
					}
					if arg == "/mnt/c/wsl.exe" {
						wslIdx = i + 1
					}
					if wslIdx >= 0 && i+1 > wslIdx && arg == "--" {
						t.Errorf("unexpected trailing -- on wsl.exe in args %q", got.Cmd.Args)
					}
					if arg == "--exec" {
						hasExec = true
					}
				}
				if !hasExec {
					t.Errorf("expected --exec for wsl.exe in args %q", got.Cmd.Args)
				}
			}
		})
	}
}

func TestDetectTabTarget(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		bins []string
		want string
	}{
		{"empty", noTmux, []string{"tmux", "wezterm", "kitty"}, ""},
		{"tmux", inTmux, []string{"tmux"}, "tmux window"},
		{"tmux env without binary falls through", map[string]string{"TMUX": "1", "WEZTERM_PANE": "1"}, []string{"wezterm"}, "WezTerm tab"},
		{"windows terminal", map[string]string{"WT_SESSION": "1"}, []string{"wt.exe", "wsl.exe"}, "Windows Terminal tab"},
		{"wezterm", map[string]string{"WEZTERM_PANE": "1"}, []string{"wezterm"}, "WezTerm tab"},
		{"kitty", map[string]string{"KITTY_LISTEN_ON": "unix:/tmp/k"}, []string{"kitty"}, "Kitty tab"},
		{"gnome-terminal", map[string]string{"DISPLAY": ":0"}, []string{"gnome-terminal", "konsole"}, "gnome-terminal tab"},
		{"konsole", map[string]string{"WAYLAND_DISPLAY": "w-0"}, []string{"konsole", "xfce4-terminal"}, "konsole tab"},
		{"xfce4-terminal", map[string]string{"DISPLAY": ":0"}, []string{"xfce4-terminal"}, "xfce4-terminal tab"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &fakeRunner{bins: map[string]string{}}
			for _, b := range tt.bins {
				r.bins[b] = "/usr/bin/" + b
			}
			l := New(Options{Runner: r, Getenv: env(tt.env)})
			if got := l.DetectTabTarget(); got != tt.want {
				t.Errorf("DetectTabTarget() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNewFallbackAndNewForSource(t *testing.T) {
	dir := t.TempDir()
	const claude = "/usr/local/bin/claude"
	const agy = "/usr/local/bin/agy"

	t.Run("New falls back to agy when claude is missing", func(t *testing.T) {
		r := newFakeRunner()
		delete(r.bins, "claude")
		environ := func() []string { return []string{"HOME=/home/u"} }
		l := New(Options{Mode: ModeSuspend, Runner: r, Getenv: env(noTmux), AgyDir: "/srv/agy", Environ: environ})
		got, err := l.New(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Cmd.Args, []string{agy}) {
			t.Errorf("args = %q, want [%q]", got.Cmd.Args, agy)
		}
		wantEnv := []string{"HOME=/home/u", "ANTIGRAVITY_CLI_DIR=/srv/agy"}
		if !reflect.DeepEqual(got.Cmd.Env, wantEnv) {
			t.Errorf("env = %q, want %q", got.Cmd.Env, wantEnv)
		}
	})

	t.Run("New prefers claude when both exist", func(t *testing.T) {
		l := New(Options{Mode: ModeSuspend, Runner: newFakeRunner(), Getenv: env(noTmux)})
		got, err := l.New(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Cmd.Args, []string{claude}) {
			t.Errorf("args = %q, want [%q]", got.Cmd.Args, claude)
		}
	})

	t.Run("NewForSource launches agy", func(t *testing.T) {
		environ := func() []string { return []string{"HOME=/home/u"} }
		l := New(Options{Mode: ModeSuspend, Runner: newFakeRunner(), Getenv: env(noTmux), AgyDir: "/srv/agy", Environ: environ})
		got, err := l.NewForSource(dir, "agy")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Cmd.Args, []string{agy}) {
			t.Errorf("args = %q, want [%q]", got.Cmd.Args, agy)
		}
		wantEnv := []string{"HOME=/home/u", "ANTIGRAVITY_CLI_DIR=/srv/agy"}
		if !reflect.DeepEqual(got.Cmd.Env, wantEnv) {
			t.Errorf("env = %q, want %q", got.Cmd.Env, wantEnv)
		}
	})

	t.Run("NewForSource launches claude for claude or empty source", func(t *testing.T) {
		l := New(Options{Mode: ModeSuspend, Runner: newFakeRunner(), Getenv: env(noTmux)})
		for _, src := range []string{"claude", ""} {
			got, err := l.NewForSource(dir, src)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Cmd.Args, []string{claude}) {
				t.Errorf("source=%q: args = %q, want [%q]", src, got.Cmd.Args, claude)
			}
		}
	})

	t.Run("NewForSource returns ErrAgyNotFound when agy missing", func(t *testing.T) {
		r := newFakeRunner()
		delete(r.bins, "agy")
		l := New(Options{Mode: ModeSuspend, Runner: r, Getenv: env(noTmux)})
		_, err := l.NewForSource(dir, "agy")
		if !errors.Is(err, ErrAgyNotFound) {
			t.Fatalf("err = %v, want ErrAgyNotFound", err)
		}
	})
}

func TestParsePPID(t *testing.T) {
	tests := []struct {
		name    string
		out     string
		want    int
		wantErr bool
	}{
		{"plain", "1234\n", 1234, false},
		{"leading spaces", "   567 \n", 567, false},
		{"zero", " 0\n", 0, false},
		{"empty", "  \n", 0, true},
		{"non-numeric", "pid\n", 0, true},
		{"negative", "-1\n", 0, true},
		{"multi-line", "12\n34\n", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePPID(tt.out)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("ppid = %d, want %d", got, tt.want)
			}
		})
	}
}
