package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/DanielTso/ccdeck/internal/config"
	"github.com/DanielTso/ccdeck/internal/core"
	"github.com/DanielTso/ccdeck/internal/demo"
	"github.com/DanielTso/ccdeck/internal/tui"
)

const (
	fixtureID       = "5f1e2d3c-0000-4000-8000-00000000abcd"
	fixtureTitle    = "Tidy the invented widget factory"
	agyFixtureID    = "9b2c3d4e-0000-4000-8000-00000000ef12"
	agyFixtureTitle = "Build the quantum sprockets"
)

// isolate points every directory ccdeck uses at temporary ones and returns
// a Claude directory holding one ended session.
func isolate(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("ANTIGRAVITY_CLI_DIR", filepath.Join(t.TempDir(), "no-agy"))
	t.Setenv("PATH", t.TempDir()) // doctor must not find tmux or claude
	dir := t.TempDir()
	lines := []string{
		`{"type":"user","uuid":"u1","timestamp":"2026-01-10T10:00:00.000Z","cwd":"/work/widgets","sessionId":"` + fixtureID + `","message":{"role":"user","content":"Make the widgets tidier"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-01-10T10:00:05.000Z","cwd":"/work/widgets","message":{"id":"m1","model":"claude-test-1","content":[{"type":"text","text":"Tidied."}],"usage":{"input_tokens":100,"output_tokens":20}}}`,
		`{"type":"ai-title","aiTitle":"` + fixtureTitle + `"}`,
		`not json`,
	}
	writeFile(t, filepath.Join(dir, "projects", "-work-widgets", fixtureID+".jsonl"), strings.Join(lines, "\n")+"\n")
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestList(t *testing.T) {
	dir := isolate(t)
	out, err := run(t, "list", "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ID", fixtureID[:8], "ended", "claude-test-1", fixtureTitle, "/work/widgets"} {
		if !strings.Contains(out, want) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}

	out, err = run(t, "list", "--json", "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	var sessions []core.Session
	if err := json.Unmarshal([]byte(out), &sessions); err != nil {
		t.Fatalf("not JSON sessions: %v\n%s", err, out)
	}
	if len(sessions) != 1 || sessions[0].ID != fixtureID || sessions[0].Turns != 1 {
		t.Errorf("sessions = %+v", sessions)
	}

	out, err = run(t, "list", "--live", "--json", "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("--live with nothing running = %q, want []", out)
	}
}

func TestListDemo(t *testing.T) {
	isolate(t)
	out, err := run(t, "list", "--demo", "--live", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var sessions []core.Session
	if err := json.Unmarshal([]byte(out), &sessions); err != nil {
		t.Fatal(err)
	}
	if len(sessions) == 0 {
		t.Fatal("the demo has live sessions")
	}
	for _, s := range sessions {
		if s.Live == nil {
			t.Errorf("--live listed ended session %s", s.ID)
		}
	}
}

func TestShow(t *testing.T) {
	dir := isolate(t)
	out, err := run(t, "show", fixtureID[:6], "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{fixtureID, fixtureTitle, "1 turns, 1 messages", "Make the widgets tidier", "Tidied."} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}

	out, err = run(t, "show", fixtureID, "--json", "-n", "1", "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Session core.Session `json:"session"`
		Entries []core.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Session.ID != fixtureID || len(got.Entries) != 1 || got.Entries[0].Text != "Tidied." {
		t.Errorf("show --json = %+v", got)
	}

	if _, err := run(t, "show", "zzz", "--claude-dir", dir); err == nil || !strings.Contains(err.Error(), "no session id starts with") {
		t.Errorf("unknown id: err = %v", err)
	}
}

func TestFindSession(t *testing.T) {
	sessions := []core.Session{{ID: "abc1"}, {ID: "abc2"}, {ID: "abd"}, {ID: "ab"}}
	tests := []struct {
		prefix, want, err string
	}{
		{prefix: "abc1", want: "abc1"},
		{prefix: "abd", want: "abd"},
		{prefix: "ab", want: "ab"}, // an exact id wins over the prefix match
		{prefix: "abc", err: "matches 2 sessions"},
		{prefix: "x", err: "no session id"},
		{prefix: "", err: "empty"},
	}
	for _, tt := range tests {
		t.Run(tt.prefix, func(t *testing.T) {
			s, err := findSession(sessions, tt.prefix)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil || s.ID != tt.want {
				t.Errorf("got %q, %v; want %q", s.ID, err, tt.want)
			}
		})
	}
}

func TestDoctor(t *testing.T) {
	dir := isolate(t)
	out, err := run(t, "doctor", "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Claude directory", "1 directories, 1 session transcripts", "0 registry files",
		"1 files read", "4 read, 1 malformed and skipped", "not found: using defaults",
		"colour profile", "[layout]",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
}

func TestConfigErrors(t *testing.T) {
	dir := isolate(t)
	if _, err := run(t, "list", "--claude-dir", dir, "--config", filepath.Join(dir, "missing.toml")); err == nil {
		t.Error("a missing --config file must be an error")
	}
	bad := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, bad, "[layout]\nlive_panes = 0\n")
	_, err := run(t, "list", "--claude-dir", dir, "--config", bad)
	if err == nil || !strings.Contains(err.Error(), "layout.live_panes") {
		t.Errorf("bad config: err = %v, want the key named", err)
	}
}

func TestDashboardRejectsUnknownTheme(t *testing.T) {
	isolate(t)
	_, err := run(t, "--demo", "--theme", "no-such-theme")
	if err == nil || !strings.Contains(err.Error(), "no-such-theme") {
		t.Errorf("err = %v, want the theme named", err)
	}
}

// A custom theme may be based on another custom theme, as the config example
// says: the UI starts on one, and it rejects a base that does not exist with
// the config key named.
func TestCustomThemeBases(t *testing.T) {
	if config.MaxThemeChain != tui.MaxThemeChain {
		t.Fatalf("config allows chains of %d custom themes, the UI %d", config.MaxThemeChain, tui.MaxThemeChain)
	}
	isolate(t)
	good := filepath.Join(t.TempDir(), "good.toml")
	writeFile(t, good, "theme = \"child\"\n[themes.child]\nbase = \"parent\"\n[themes.parent]\nbase = \"paper\"\naccent = \"#ff8800\"\n")
	s := settings{configPath: good}
	cfg, err := loadConfig(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tui.New(tuiOptions(cfg.Config, "", demo.New(demo.Options{}), newLauncher(cfg.Config, s))); err != nil {
		t.Fatalf("the UI rejects a custom theme on a custom base: %v", err)
	}

	bad := filepath.Join(t.TempDir(), "bad.toml")
	writeFile(t, bad, "[themes.child]\nbase = \"parent\"\n[themes.parent]\nbase = \"neon\"\n")
	_, err = run(t, "--demo", "--config", bad)
	if err == nil || !strings.Contains(err.Error(), "key themes.parent.base") || !strings.Contains(err.Error(), `"neon"`) {
		t.Errorf("err = %v, want the config key and the base named", err)
	}
}

func TestTUIOptions(t *testing.T) {
	cfg := config.Default()
	cfg.Theme = "mine"
	cfg.Themes["mine"] = config.Theme{Base: "paper", Colors: map[string]string{"accent": "#ff8800"}}
	cfg.Keys["quit"] = []string{"x"}
	cfg.Layout = config.Layout{PreviewRatio: 0.4, LivePanes: 6, GroupByProject: true}
	st := demo.New(demo.Options{})
	l := newLauncher(cfg, settings{})

	o := tuiOptions(cfg, "", st, l)
	if o.Theme != "mine" || o.Themes["mine"].Base != "paper" || o.Themes["mine"].Colors["accent"] != "#ff8800" {
		t.Errorf("themes not carried over: %+v", o)
	}
	wantLayout := tui.Layout{PreviewRatio: 0.4, HidePreview: true, LivePanes: 6, GroupByProject: true}
	if !reflect.DeepEqual(o.Layout, wantLayout) || o.Keys["quit"][0] != "x" {
		t.Errorf("layout or keys not carried over: %+v", o)
	}
	if _, err := tui.New(o); err != nil {
		t.Errorf("the UI rejects a translated config: %v", err)
	}
	if o := tuiOptions(cfg, "paper", st, l); o.Theme != "paper" {
		t.Errorf("--theme does not override the config: %q", o.Theme)
	}
}

func TestTUIOptionsTranslations(t *testing.T) {
	cfg := config.Default()
	cfg.Layout = config.Layout{
		PreviewRatio:   0.65,
		ShowPreview:    true,
		LivePanes:      8,
		LiveLayout:     config.LiveMainSide,
		GroupByProject: true,
		PaneColorMode:  config.PaneColorByProject,
		PaneColors:     []string{"#112233", "202"},
		Panes: map[string]config.PaneColors{
			"list":   {Border: "#111", Title: "#222"},
			"live_1": {Badge: "15"},
		},
	}
	cfg.Typography = config.Typography{
		Glyphs:   config.GlyphsNerd,
		Borders:  config.BordersThick,
		Density:  config.DensityComfortable,
		TabStyle: config.TabBracket,
		Italic:   false,
		Markdown: false,
	}
	cfg.StatusLine = config.StatusLine{
		Enabled:       false,
		ShowResources: false,
		ShowBurnRate:  false,
		ShowSelfMem:   true,
	}

	st := demo.New(demo.Options{})
	l := newLauncher(cfg, settings{})
	o := tuiOptions(cfg, "", st, l)
	cfg.Layout.PaneColors[0] = "#000000"

	wantLayout := tui.Layout{
		PreviewRatio:   0.65,
		HidePreview:    false,
		LivePanes:      8,
		LiveLayout:     config.LiveMainSide,
		GroupByProject: true,
		PaneColorMode:  config.PaneColorByProject,
		PaneColors:     []string{"#112233", "202"},
		Panes: map[string]tui.PaneColorSpec{
			"list":   {Border: "#111", Title: "#222"},
			"live_1": {Badge: "15"},
		},
	}
	if !reflect.DeepEqual(o.Layout, wantLayout) {
		t.Errorf("Layout = %+v, want %+v", o.Layout, wantLayout)
	}
	wantTypography := tui.Typography{
		Glyphs:     config.GlyphsNerd,
		Borders:    config.BordersThick,
		Density:    config.DensityComfortable,
		TabStyle:   config.TabBracket,
		NoItalic:   true,
		NoMarkdown: true,
	}
	if o.Typography != wantTypography {
		t.Errorf("Typography = %+v, want %+v", o.Typography, wantTypography)
	}
	wantStatusLine := tui.StatusLine{
		Enabled:       false,
		ShowResources: false,
		ShowBurnRate:  false,
		ShowSelfMem:   true,
	}
	if o.StatusLine != wantStatusLine {
		t.Errorf("StatusLine = %+v, want %+v", o.StatusLine, wantStatusLine)
	}
	if _, err := tui.New(o); err != nil {
		t.Errorf("tui.New rejected translated options: %v", err)
	}
}

func TestTUIOptionsWithSave(t *testing.T) {
	isolate(t)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, cfgPath, `theme = "ember"

[resume]
mode = "tab"
claude = "/usr/local/bin/claude"
agy = "/usr/local/bin/agy"

[keys]
quit = ["x"]

[themes.mine]
base = "paper"
accent = "#ff8800"

[prices."claude-test-1"]
input = 3.0
output = 15.0
cache_read = 0.3
cache_write_5m = 3.75
cache_write_1h = 6.0
`)

	loaded, err := loadConfig(settings{configPath: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	st := demo.New(demo.Options{})
	l := newLauncher(loaded.Config, settings{})
	o := tuiOptionsWithSave(loaded, "", st, l)
	if o.SaveSettings == nil {
		t.Fatal("SaveSettings callback is nil")
	}

	err = o.SaveSettings(tui.SavedSettings{
		Theme: "mine",
		Layout: tui.Layout{
			PreviewRatio:   0.7,
			HidePreview:    true,
			LivePanes:      6,
			LiveLayout:     config.LiveColumns,
			GroupByProject: true,
			PaneColorMode:  config.PaneColorBySource,
			PaneColors:     []string{"#abcdef", "202"},
			Panes: map[string]tui.PaneColorSpec{
				"preview": {Border: "#111", Title: "#222", Badge: "15"},
			},
		},
		Typography: tui.Typography{
			Glyphs:     config.GlyphsASCII,
			Borders:    config.BordersSharp,
			Density:    config.DensityComfortable,
			TabStyle:   config.TabUnderline,
			NoItalic:   true,
			NoMarkdown: true,
		},
		StatusLine: tui.StatusLine{
			Enabled:       false,
			ShowResources: false,
			ShowBurnRate:  true,
			ShowSelfMem:   true,
		},
	})
	if err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	got, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload saved config: %v", err)
	}
	if got.Theme != "mine" {
		t.Errorf("Theme = %q, want mine", got.Theme)
	}
	wantLayout := config.Layout{
		PreviewRatio:   0.7,
		ShowPreview:    false,
		LivePanes:      6,
		LiveLayout:     config.LiveColumns,
		GroupByProject: true,
		PaneColorMode:  config.PaneColorBySource,
		PaneColors:     []string{"#abcdef", "202"},
		Panes: map[string]config.PaneColors{
			"preview": {Border: "#111", Title: "#222", Badge: "15"},
		},
	}
	if !reflect.DeepEqual(got.Layout, wantLayout) {
		t.Errorf("Layout = %+v, want %+v", got.Layout, wantLayout)
	}
	wantTypography := config.Typography{
		Glyphs:   config.GlyphsASCII,
		Borders:  config.BordersSharp,
		Density:  config.DensityComfortable,
		TabStyle: config.TabUnderline,
		Italic:   false,
		Markdown: false,
	}
	if got.Typography != wantTypography {
		t.Errorf("Typography = %+v, want %+v", got.Typography, wantTypography)
	}
	wantStatusLine := config.StatusLine{
		Enabled:       false,
		ShowResources: false,
		ShowBurnRate:  true,
		ShowSelfMem:   true,
	}
	if got.StatusLine != wantStatusLine {
		t.Errorf("StatusLine = %+v, want %+v", got.StatusLine, wantStatusLine)
	}
	if !reflect.DeepEqual(got.Resume, loaded.Resume) {
		t.Errorf("Resume changed: got %+v, want %+v", got.Resume, loaded.Resume)
	}
	if !reflect.DeepEqual(got.Keys, loaded.Keys) {
		t.Errorf("Keys changed: got %+v, want %+v", got.Keys, loaded.Keys)
	}
	if !reflect.DeepEqual(got.Themes, loaded.Themes) {
		t.Errorf("Themes changed: got %+v, want %+v", got.Themes, loaded.Themes)
	}
	if !reflect.DeepEqual(got.Prices, loaded.Prices) {
		t.Errorf("Prices changed: got %+v, want %+v", got.Prices, loaded.Prices)
	}

	// Zero-value Layout and Typography in SavedSettings fall back to defaults so config.Save validates.
	if err := o.SaveSettings(tui.SavedSettings{Theme: "paper"}); err != nil {
		t.Fatalf("SaveSettings with zero-value Layout/Typography: %v", err)
	}
	gotDefaulted, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload defaulted saved config: %v", err)
	}
	if gotDefaulted.Theme != "paper" || gotDefaulted.Layout.PreviewRatio != config.Default().Layout.PreviewRatio || gotDefaulted.Typography.Glyphs != config.Default().Typography.Glyphs {
		t.Errorf("unexpected defaulted config: %+v", gotDefaulted)
	}
	if !reflect.DeepEqual(gotDefaulted.Prices, loaded.Prices) || !reflect.DeepEqual(gotDefaulted.Keys, loaded.Keys) || !reflect.DeepEqual(gotDefaulted.Resume, loaded.Resume) {
		t.Errorf("preserved sections lost on second save: %+v", gotDefaulted)
	}
}

func TestTUIOptionsWithSaveReloadsAndPreservesThemeOverride(t *testing.T) {
	isolate(t)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	initial := `theme = "ember"

[prices."claude-old"]
input = 1.0
output = 2.0
cache_read = 0.1
cache_write_5m = 1.25
cache_write_1h = 2.0
`
	writeFile(t, cfgPath, initial)

	loaded, err := loadConfig(settings{configPath: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	st := demo.New(demo.Options{})
	l := newLauncher(loaded.Config, settings{})
	o := tuiOptionsWithSave(loaded, "contrast", st, l)
	if o.Theme != "contrast" {
		t.Fatalf("initial o.Theme = %q, want contrast", o.Theme)
	}

	// Simulate an external edit adding a new price entry on disk after startup.
	external := initial + `
[prices."claude-new"]
input = 5.0
output = 25.0
cache_read = 0.5
cache_write_5m = 6.25
cache_write_1h = 10.0
`
	writeFile(t, cfgPath, external)

	// Saving while Theme still equals --theme override must preserve config.toml's
	// theme ("ember") and keep the external Prices edit.
	if err := o.SaveSettings(tui.SavedSettings{
		Theme: "contrast",
		Layout: tui.Layout{
			PreviewRatio: 0.65,
			LivePanes:    8,
		},
	}); err != nil {
		t.Fatalf("SaveSettings with --theme unchanged: %v", err)
	}

	got, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if got.Theme != "ember" {
		t.Errorf("Theme = %q, want ember (CLI --theme override must not clobber config.toml)", got.Theme)
	}
	if got.Layout.PreviewRatio != 0.65 || got.Layout.LivePanes != 8 {
		t.Errorf("Layout = %+v, want PreviewRatio=0.65 LivePanes=8", got.Layout)
	}
	if _, ok := got.Prices["claude-new"]; !ok {
		t.Errorf("external Prices edit lost on save: %+v", got.Prices)
	}
	if _, ok := got.Prices["claude-old"]; !ok {
		t.Errorf("existing Prices entry lost on save: %+v", got.Prices)
	}

	// Explicitly choosing a different theme in the UI updates config.toml.
	if err := o.SaveSettings(tui.SavedSettings{Theme: "paper"}); err != nil {
		t.Fatalf("SaveSettings with explicit theme change: %v", err)
	}
	gotChanged, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload after theme change: %v", err)
	}
	if gotChanged.Theme != "paper" {
		t.Errorf("Theme = %q, want paper", gotChanged.Theme)
	}

	// Explicitly switching to autoTheme ("") updates config.toml to "".
	if err := o.SaveSettings(tui.SavedSettings{Theme: ""}); err != nil {
		t.Fatalf("SaveSettings with autoTheme: %v", err)
	}
	gotAuto, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload after autoTheme: %v", err)
	}
	if gotAuto.Theme != "" {
		t.Errorf("Theme = %q, want empty (autoTheme)", gotAuto.Theme)
	}

	// Corrupt user edit on disk must return an error without clobbering the file.
	const corrupt = "[layout]\nlive_panes = 0\n"
	writeFile(t, cfgPath, corrupt)
	if err := o.SaveSettings(tui.SavedSettings{Theme: "paper"}); err == nil {
		t.Fatal("SaveSettings succeeded despite invalid config.toml on disk")
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != corrupt {
		t.Errorf("corrupt config file was overwritten: got %q, want %q", string(raw), corrupt)
	}
}

// Every layout the config accepts, the UI must accept too.
func TestConfigBoundsSuitTheUI(t *testing.T) {
	st := demo.New(demo.Options{})
	for _, lay := range []config.Layout{
		{PreviewRatio: config.MinPreviewRatio, LivePanes: config.MinLivePanes},
		{PreviewRatio: config.MaxPreviewRatio, LivePanes: config.MaxLivePanes},
	} {
		cfg := config.Default()
		cfg.Layout = lay
		if _, err := tui.New(tuiOptions(cfg, "", st, newLauncher(cfg, settings{}))); err != nil {
			t.Errorf("layout %+v: %v", lay, err)
		}
	}
}

func TestIndexPrices(t *testing.T) {
	got := indexPrices(map[string]config.Price{"m": {Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5}})
	p := got["m"]
	if p.Input != 1 || p.Output != 2 || p.CacheRead != 3 || p.CacheWrite5m != 4 || p.CacheWrite1h != 5 || p.WebSearch != 0 {
		t.Errorf("price = %+v", p)
	}
}

func TestLaunchClaudeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	def := filepath.Join(home, ".claude")
	alt := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		s    settings
		env  string
		want string
	}{
		{"default, variable unset", settings{}, "", ""},
		{"flag", settings{claudeDir: alt}, "", alt},
		{"flag naming the default", settings{claudeDir: def}, "", ""},
		{"relative flag becomes absolute", settings{claudeDir: "rel/dir"}, "", filepath.Join(wd, "rel/dir")},
		{"variable", settings{}, alt, alt},
		{"flag beats variable", settings{claudeDir: alt}, "/elsewhere", alt},
		{"demo", settings{claudeDir: alt, demo: true}, alt, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CLAUDE_CONFIG_DIR", tt.env)
			if got := launchClaudeDir(tt.s, tt.env); got != tt.want {
				t.Errorf("launchClaudeDir = %q, want %q", got, tt.want)
			}
		})
	}
}

// Every string list, show and doctor print from a transcript is cleaned of
// escape sequences, which could otherwise retitle or reprogram the terminal.
func TestPrintedTranscriptFieldsAreCleaned(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	const evil = "\x1b]0;PWN\x07\x1b[31m"
	id := "6a1e2d3c-0000-4000-8000-00000000abcd"
	proj := filepath.Join(dir, "projects", "-work-evil")
	cwd := "/work/ev" + evil + "il"
	lines := []string{
		`{"type":"user","uuid":"u1","timestamp":"2026-01-10T10:00:00.000Z","cwd":` + jsonString(t, cwd) + `,"gitBranch":` + jsonString(t, "br"+evil) + `,"sessionId":"` + id + `","message":{"role":"user","content":"Do it"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-01-10T10:00:05.000Z","message":{"id":"m1","model":` + jsonString(t, "claude-x"+evil) + `,"content":[{"type":"tool_use","id":"t1","name":` + jsonString(t, "Bash"+evil) + `,"input":{"command":"ls"}}],"usage":{"input_tokens":100,"output_tokens":20}}}`,
	}
	writeFile(t, filepath.Join(proj, id+".jsonl"), strings.Join(lines, "\n")+"\n")
	sub := filepath.Join(proj, id, "subagents")
	writeFile(t, filepath.Join(sub, "agent-ag1.jsonl"),
		`{"type":"assistant","uuid":"s1","timestamp":"2026-01-10T10:00:06.000Z","isSidechain":true,"message":{"id":"m2","model":`+jsonString(t, "claude-y"+evil)+`,"content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":5,"output_tokens":1}}}`+"\n")
	writeFile(t, filepath.Join(sub, "agent-ag1.meta.json"), `{"agentType":`+jsonString(t, "Explore"+evil)+`,"description":"look"}`)

	// Make the session live, owned by this test process, so doctor lists it.
	if stat, err := os.ReadFile("/proc/self/stat"); err == nil {
		f := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
		writeFile(t, filepath.Join(dir, "sessions", "1.json"), fmt.Sprintf(
			`{"pid":%d,"sessionId":"%s","cwd":%s,"procStart":"%s","status":"idle","name":%s}`,
			os.Getpid(), id, jsonString(t, cwd), f[19], jsonString(t, "n"+evil)))
	}

	for _, args := range [][]string{{"list"}, {"show", id[:6]}, {"show", id[:6], "--markdown"}, {"doctor"}} {
		t.Run(args[0], func(t *testing.T) {
			out, err := run(t, append(args, "--claude-dir", dir)...)
			if err != nil {
				t.Fatal(err)
			}
			if strings.ContainsAny(out, "\x1b\x07") {
				t.Errorf("output carries escape sequences: %q", out)
			}
		})
	}
}

func jsonString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A wrong Claude directory is an error naming it, not an empty listing.
func TestMissingClaudeDir(t *testing.T) {
	isolate(t)
	missing := filepath.Join(t.TempDir(), "typo")
	for _, args := range [][]string{{"list"}, {"show", "abc"}} {
		_, err := run(t, append(args, "--claude-dir", missing)...)
		if err == nil || !strings.Contains(err.Error(), missing) || !strings.Contains(err.Error(), "--claude-dir") {
			t.Errorf("%s: err = %v, want the directory named", args[0], err)
		}
	}
	out, err := run(t, "doctor", "--claude-dir", missing)
	if err != nil {
		t.Fatalf("doctor fails instead of reporting: %v", err)
	}
	if !strings.Contains(out, "not run") || !strings.Contains(out, "colour profile") {
		t.Errorf("doctor output:\n%s", out)
	}
}

// A value the UI rejects is reported with the file and key it came from.
func TestUIErrorsNameTheConfigKey(t *testing.T) {
	isolate(t)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	for _, tt := range []struct{ file, want string }{
		{`theme = "nosuch"`, "key theme: unknown theme"},
		{"[keys]\nfork = [\"q\"]", "key keys.fork: key \"q\" is bound to both"},
	} {
		writeFile(t, cfgPath, tt.file+"\n")
		_, err := run(t, "--demo", "--config", cfgPath)
		if err == nil || !strings.Contains(err.Error(), cfgPath) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want the file and %q", tt.file, err, tt.want)
		}
	}
	_, err := run(t, "--demo", "--theme", "nosuch")
	if err == nil || !strings.HasPrefix(err.Error(), "--theme: ") {
		t.Errorf("--theme: err = %v", err)
	}
}

// isolateTiers is isolate plus a fast message and a price cache with fast
// rates for claude-test-1 and long-prompt rates for another model.
func isolateTiers(t *testing.T) string {
	t.Helper()
	dir := isolate(t)
	fast := `{"type":"assistant","uuid":"a2","timestamp":"2026-01-10T10:01:00.000Z","cwd":"/work/widgets","message":{"id":"m2","model":"claude-test-1","content":[{"type":"text","text":"Quick."}],"usage":{"input_tokens":1000,"output_tokens":10,"speed":"fast"}}}`
	f, err := os.OpenFile(filepath.Join(dir, "projects", "-work-widgets", fixtureID+".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(fast + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	writeFile(t, filepath.Join(dir, ".claude.json"), `{"additionalModelCostsCache":{`+
		`"claude-test-1":{"inputTokens":1,"outputTokens":1,"promptCacheWriteTokens":1,"promptCacheReadTokens":1,"fast":{"inputTokens":2,"outputTokens":2,"promptCacheWriteTokens":2,"promptCacheReadTokens":2}},`+
		`"claude-test-2":{"inputTokens":1,"outputTokens":1,"longPrompt":{"abovePromptTokens":100000,"inputTokens":2,"outputTokens":2}}}}`)
	return dir
}

func TestTierDisplay(t *testing.T) {
	dir := isolateTiers(t)
	out, err := run(t, "show", fixtureID[:6], "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"claude-test-1: ", "claude-test-1 (fast): ", "estimate"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "+fast") {
		t.Errorf("show prints a raw usage key:\n%s", out)
	}
	out, err = run(t, "show", fixtureID, "--json", "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Session core.Session `json:"session"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	// 100×1 + 20×1 standard, 1000×2 + 10×2 fast, per million tokens.
	if s := got.Session; s.CostKind != core.CostEstimated || s.CostUSD < 0.00213999 || s.CostUSD > 0.00214001 || s.Model != "claude-test-1" {
		t.Errorf("cost %v %v model %q, want 0.00214 estimated on claude-test-1", s.CostUSD, s.CostKind, s.Model)
	}

	out, err = run(t, "list", "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "claude-test-1 ") || strings.Contains(out, "fast") {
		t.Errorf("list must show the plain model id:\n%s", out)
	}

	out, err = run(t, "doctor", "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"2 models priced (", "1 with fast rates", "1 with long-prompt rates",
		"price tiers", "claude-test-1 (fast) in 1 session",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
}

func TestDoctorUnpricedTier(t *testing.T) {
	dir := isolateTiers(t)
	writeFile(t, filepath.Join(dir, ".claude.json"), `{"additionalModelCostsCache":{"claude-test-1":{"inputTokens":1,"outputTokens":1}}}`)
	out, err := run(t, "doctor", "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "claude-test-1 (fast) in 1 session, no price") {
		t.Errorf("doctor does not flag the unpriced tier:\n%s", out)
	}
	out, err = run(t, "doctor", "--claude-dir", isolate(t))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "price tiers") || !strings.Contains(out, "none used") {
		t.Errorf("doctor without tiered usage:\n%s", out)
	}
}

// An unknown context (no reply yet, or a compaction since the last reply)
// is shown as unknown by show, not as "0 (window unknown)".
func TestContextLong(t *testing.T) {
	for _, tt := range []struct {
		s    core.Session
		want string
	}{
		{core.Session{}, "-"},
		{core.Session{ContextTokens: 64_376, ContextWindow: 1_000_000}, "64.4k of 1M (6%)"},
		{core.Session{ContextTokens: 64_376}, "64.4k (window unknown)"},
	} {
		if got := contextLong(tt.s); got != tt.want {
			t.Errorf("contextLong(%d of %d) = %q, want %q", tt.s.ContextTokens, tt.s.ContextWindow, got, tt.want)
		}
	}
}

// isolateAgy returns a temporary Antigravity CLI directory holding one ended
// session newer than isolate's Claude fixture.
func isolateAgy(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	lines := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-01-11T12:00:00.000Z","content":"` + agyFixtureTitle + `"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-01-11T12:00:05.000Z","model":"gemini-2.5-pro","input_tokens":200,"cache_read_tokens":50,"output_tokens":40,"content":"Sprockets built.","tool_calls":[{"name":"read_file","args":{"Path":"/work/sprockets/main.go"}}]}`,
		`not json`,
	}
	writeFile(t, filepath.Join(dir, "brain", agyFixtureID, ".system_generated", "logs", "transcript.jsonl"), strings.Join(lines, "\n")+"\n")
	return dir
}

func TestAgyList(t *testing.T) {
	isolate(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "no-claude"))
	agyDir := isolateAgy(t)

	out, err := run(t, "list", "--agy-dir", agyDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ID", agyFixtureID[:8], "ended", "gemini-2.5-pro", agyFixtureTitle, "/work/sprockets"} {
		if !strings.Contains(out, want) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}

	out, err = run(t, "list", "--json", "--agy-dir", agyDir)
	if err != nil {
		t.Fatal(err)
	}
	var sessions []core.Session
	if err := json.Unmarshal([]byte(out), &sessions); err != nil {
		t.Fatalf("not JSON sessions: %v\n%s", err, out)
	}
	if len(sessions) != 1 || sessions[0].ID != agyFixtureID || sessions[0].Source != "agy" || sessions[0].Turns != 1 {
		t.Errorf("sessions = %+v", sessions)
	}
}

func TestListMergedClaudeAndAgy(t *testing.T) {
	claudeDir := isolate(t)
	agyDir := isolateAgy(t)

	out, err := run(t, "list", "--claude-dir", claudeDir, "--agy-dir", agyDir, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var sessions []core.Session
	if err := json.Unmarshal([]byte(out), &sessions); err != nil {
		t.Fatalf("not JSON sessions: %v\n%s", err, out)
	}
	if len(sessions) != 2 {
		t.Fatalf("got %d sessions, want 2: %+v", len(sessions), sessions)
	}
	if sessions[0].ID != agyFixtureID || sessions[0].Source != "agy" {
		t.Errorf("sessions[0] = %+v, want agy session first", sessions[0])
	}
	if sessions[1].ID != fixtureID {
		t.Errorf("sessions[1] = %+v, want claude session second", sessions[1])
	}
	if !sessions[0].LastActivity.After(sessions[1].LastActivity) {
		t.Errorf("sessions not sorted by LastActivity descending: %v <= %v", sessions[0].LastActivity, sessions[1].LastActivity)
	}
}

func TestAgyShow(t *testing.T) {
	isolate(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "no-claude"))
	agyDir := isolateAgy(t)

	out, err := run(t, "show", agyFixtureID[:6], "--agy-dir", agyDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{agyFixtureID, "source     agy", agyFixtureTitle, "agy  Sprockets built."} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "claude  Sprockets built.") {
		t.Errorf("agy show used claude tag:\n%s", out)
	}
}

func TestOpenStoreWithUnsetHome(t *testing.T) {
	claudeDir := isolate(t)
	agyDir := isolateAgy(t)
	t.Setenv("HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("ANTIGRAVITY_CLI_DIR", "")

	out, err := run(t, "list", "--claude-dir", claudeDir, "--json")
	if err != nil {
		t.Fatalf("list --claude-dir with unset HOME: %v", err)
	}
	if !strings.Contains(out, fixtureID) {
		t.Errorf("list output missing claude session: %s", out)
	}

	out, err = run(t, "list", "--agy-dir", agyDir, "--json")
	if err != nil {
		t.Fatalf("list --agy-dir with unset HOME: %v", err)
	}
	if !strings.Contains(out, agyFixtureID) {
		t.Errorf("list output missing agy session: %s", out)
	}
}

func TestDoctorClaudeAndAgy(t *testing.T) {
	claudeDir := isolate(t)
	agyDir := isolateAgy(t)

	out, err := run(t, "doctor", "--claude-dir", claudeDir, "--agy-dir", agyDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Claude directory",
		"1 directories, 1 session transcripts",
		"Antigravity CLI directory",
		"1 session transcript",
		"3 read, 1 malformed and skipped",
		"agy",
		"colour profile",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
}

func TestMissingAgyDir(t *testing.T) {
	isolate(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "no-claude"))
	missing := filepath.Join(t.TempDir(), "missing-agy")

	for _, args := range [][]string{{"list"}, {"show", "abc"}} {
		_, err := run(t, append(args, "--agy-dir", missing)...)
		if err == nil || !strings.Contains(err.Error(), missing) || !strings.Contains(err.Error(), "--agy-dir") {
			t.Errorf("%s: err = %v, want the directory and --agy-dir named", args[0], err)
		}
	}
	out, err := run(t, "doctor", "--agy-dir", missing)
	if err != nil {
		t.Fatalf("doctor fails instead of reporting: %v", err)
	}
	if !strings.Contains(out, "Antigravity CLI directory") || !strings.Contains(out, "not run") {
		t.Errorf("doctor output:\n%s", out)
	}
}

func TestMissingBothDefaultDirs(t *testing.T) {
	isolate(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(t.TempDir(), "no-claude"))

	_, err := run(t, "list")
	if err == nil {
		t.Fatal("expected error when both directories are missing")
	}
	for _, want := range []string{"--claude-dir", "CLAUDE_CONFIG_DIR", "--agy-dir", "ANTIGRAVITY_CLI_DIR", "ccdeck doctor"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}

func TestAgyPrices(t *testing.T) {
	got := agyPrices(map[string]config.Price{"m": {Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5}})
	p := got["m"]
	if p.Input != 1 || p.Output != 2 || p.CacheRead != 3 || p.CacheWrite5m != 4 || p.CacheWrite1h != 5 {
		t.Errorf("price = %+v", p)
	}
}

func TestLaunchAgyDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	def := filepath.Join(home, ".gemini", "antigravity-cli")
	alt := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		s    settings
		env  string
		want string
	}{
		{"default, variable unset", settings{}, "", ""},
		{"flag", settings{agyDir: alt}, "", alt},
		{"flag naming the default", settings{agyDir: def}, "", ""},
		{"relative flag becomes absolute", settings{agyDir: "rel/dir"}, "", filepath.Join(wd, "rel/dir")},
		{"variable", settings{}, alt, alt},
		{"flag beats variable", settings{agyDir: alt}, "/elsewhere", alt},
		{"demo", settings{agyDir: alt, demo: true}, alt, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ANTIGRAVITY_CLI_DIR", tt.env)
			if got := launchAgyDir(tt.s, tt.env); got != tt.want {
				t.Errorf("launchAgyDir = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestShowMarkdown(t *testing.T) {
	dir := isolate(t)

	out, err := run(t, "show", fixtureID[:6], "--markdown", "--claude-dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# " + fixtureTitle,
		"- **Session:** `" + fixtureID + "`",
		"- **Model:** claude-test-1",
		"## Token Usage",
		"| Model | Total | Fresh | Input | Output | Cache Read | Cache Write |",
		"| claude-test-1 |",
		"## Conversation",
		"### You (",
		"Make the widgets tidier",
		"### Assistant (",
		"Tidied.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("show --markdown lacks %q:\n%s", want, out)
		}
	}

	_, err = run(t, "show", fixtureID[:6], "--json", "--markdown", "--claude-dir", dir)
	if err == nil || !strings.Contains(err.Error(), "--json and --markdown cannot be used together") {
		t.Errorf("--json --markdown: err = %v", err)
	}
}

func TestWriteShowMarkdownSections(t *testing.T) {
	now := time.Date(2026, 1, 10, 10, 5, 0, 0, time.UTC)
	sess := core.Session{
		ID:            "abcd1234-0000-4000-8000-000000000001",
		Source:        "claude",
		ProjectDir:    "/work/widgets",
		GitBranch:     "main",
		Model:         "claude-sonnet-4",
		StartedAt:     now.Add(-5 * time.Minute),
		LastActivity:  now.Add(-1 * time.Minute),
		Turns:         2,
		Messages:      2,
		ToolCalls:     1,
		ContextTokens: 50000,
		ContextWindow: 200000,
		CostUSD:       0.42,
		CostKind:      core.CostEstimated,
		Usage: map[string]core.Usage{
			"claude-sonnet-4": {Input: 1000, Output: 200, CacheRead: 3000, CacheWrite5m: 500},
		},
		Subagents: []core.Subagent{
			{
				ID:          "subagent-99887766",
				Type:        "Explore",
				Description: "Check widget layout",
				Usage:       core.Usage{Input: 400, Output: 100},
			},
		},
	}
	entries := []core.Entry{
		{Kind: core.EntryPrompt, Time: now.Add(-4 * time.Minute), Text: "Inspect widgets"},
		{Kind: core.EntryThinking, Time: now.Add(-3 * time.Minute), Text: "Line one\nLine two"},
		{Kind: core.EntryToolUse, Time: now.Add(-2 * time.Minute), Tool: "Bash", Text: "go test ./..."},
		{Kind: core.EntryToolResult, Time: now.Add(-2 * time.Minute), Text: "FAIL\n```nested```", IsError: true},
		{Kind: core.EntryCommand, Time: now.Add(-1 * time.Minute), Text: "/compact"},
		{Kind: core.EntryCompact, Time: now.Add(-1 * time.Minute), Text: "Compacted history"},
		{Kind: core.EntryText, Time: now, Text: "All done."},
	}

	var buf strings.Builder
	if err := writeShowMarkdown(&buf, sess, entries, now); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"# " + sess.ID,
		"- **Source:** claude",
		"- **Branch:** main",
		"## Token Usage",
		"| claude-sonnet-4 | 4.7k | 1.7k | 1k | 200 | 3k | 500 |",
		"## Subagents",
		"- **subagent** (`Explore`): Check widget layout — 500 tokens",
		"## Conversation",
		"> *Thinking:* (",
		"> Line two",
		"**Tool: Bash**",
		"```text\ngo test ./...\n```",
		"**Tool Result (error)**",
		"````text\nFAIL\n```nested```\n````",
		"### Command",
		"*Conversation compacted",
		"### Assistant",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("writeShowMarkdown lacks %q:\n%s", want, out)
		}
	}
}

func TestCompletion(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			out, err := run(t, "completion", shell)
			if err != nil {
				t.Fatalf("completion %s: %v", shell, err)
			}
			if !strings.Contains(out, "ccdeck") {
				t.Errorf("completion %s output missing ccdeck:\n%s", shell, out)
			}
		})
	}

	for _, args := range [][]string{
		{"completion"},
		{"completion", "tcsh"},
		{"completion", "bash", "extra"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			if _, err := run(t, args...); err == nil {
				t.Errorf("%v: expected error, got nil", args)
			}
		})
	}
}

func TestDoctorTabLauncher(t *testing.T) {
	clearTabEnv := func(t *testing.T) {
		t.Helper()
		for _, k := range []string{"TMUX", "WT_SESSION", "WEZTERM_PANE", "KITTY_LISTEN_ON", "DISPLAY", "WAYLAND_DISPLAY"} {
			t.Setenv(k, "")
		}
	}

	t.Run("none detected", func(t *testing.T) {
		dir := isolate(t)
		clearTabEnv(t)
		out, err := run(t, "doctor", "--claude-dir", dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"auto, which means suspend here",
			"none detected (set TMUX, WT_SESSION, WEZTERM_PANE or KITTY_LISTEN_ON for detached tabs)",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("doctor lacks %q:\n%s", want, out)
			}
		}
	})

	t.Run("inside tmux keeps tmux-window", func(t *testing.T) {
		dir := isolate(t)
		clearTabEnv(t)
		t.Setenv("TMUX", "/tmp/tmux-1000/default,123,0")
		out, err := run(t, "doctor", "--claude-dir", dir)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "auto, which means tmux-window here") {
			t.Errorf("doctor lacks tmux-window auto description:\n%s", out)
		}
	})

	t.Run("native tab target", func(t *testing.T) {
		dir := isolate(t)
		clearTabEnv(t)
		binDir := t.TempDir()
		writeFile(t, filepath.Join(binDir, "wezterm"), "#!/bin/sh\nexit 0\n")
		if err := os.Chmod(filepath.Join(binDir, "wezterm"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", binDir)
		t.Setenv("WEZTERM_PANE", "1")
		out, err := run(t, "doctor", "--claude-dir", dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"auto, which means WezTerm tab here",
			"tab launcher      WezTerm tab",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("doctor lacks %q:\n%s", want, out)
			}
		}
	})
}

func TestTUIOptionsWithSaveConcurrent(t *testing.T) {
	isolate(t)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, cfgPath, "theme = \"ember\"\n")

	loaded, err := loadConfig(settings{configPath: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	st := demo.New(demo.Options{})
	l := newLauncher(loaded.Config, settings{})
	o := tuiOptionsWithSave(loaded, "", st, l)

	const workers = 8
	const iters = 10
	errs := make(chan error, workers*iters)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range iters {
				theme := "ember"
				if (id+i)%2 == 1 {
					theme = "paper"
				}
				if err := o.SaveSettings(tui.SavedSettings{
					Theme: theme,
					Layout: tui.Layout{
						PreviewRatio: 0.5,
						LivePanes:    4,
					},
				}); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent SaveSettings failed: %v", err)
	}
	if _, err := config.Load(cfgPath); err != nil {
		t.Fatalf("config unreadable after concurrent saves: %v", err)
	}
}

func TestShortIDMultibyteUTF8(t *testing.T) {
	in := "αβγδεζηθικλμ"
	got := shortID(in)
	if !utf8.ValidString(got) {
		t.Fatalf("shortID(%q) = %q is invalid UTF-8", in, got)
	}
	if gotRunes := len([]rune(got)); gotRunes != 8 {
		t.Errorf("rune count = %d, want 8 (%q)", gotRunes, got)
	}
	if got != "αβγδεζηθ" {
		t.Errorf("shortID(%q) = %q, want αβγδεζηθ", in, got)
	}
}

func TestDoctorUnsetHomeWithAgyDir(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("PATH", t.TempDir())

	agyDir := isolateAgy(t)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, cfgPath, "theme = \"ember\"\n")

	out, err := run(t, "doctor", "--agy-dir", agyDir, "--config", cfgPath)
	if err != nil {
		t.Fatalf("doctor failed with unset HOME: %v\n%s", err, out)
	}
	for _, want := range []string{
		"Claude directory",
		"not run:",
		"Antigravity CLI directory",
		"1 session transcript",
		"colour profile",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out)
		}
	}
}

func TestDoctorUnsetHomeWithClaudeDir(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("ANTIGRAVITY_CLI_DIR", "")
	t.Setenv("PATH", t.TempDir())

	claudeDir := isolate(t)
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, cfgPath, "theme = \"ember\"\n")

	out, err := run(t, "doctor", "--claude-dir", claudeDir, "--config", cfgPath)
	if err != nil {
		t.Fatalf("doctor failed with unset HOME: %v\n%s", err, out)
	}
	for _, want := range []string{
		"Claude directory",
		"Antigravity CLI directory",
		"not run:",
		"colour profile",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output lacks %q:\n%s", want, out)
		}
	}
}
