package config

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestDefaultPath(t *testing.T) {
	tests := []struct {
		name string
		xdg  string
		home string
		want string
	}{
		{"xdg", "/xdg/conf", "/home/u", "/xdg/conf/ccdeck/config.toml"},
		{"xdg unset", "", "/home/u", "/home/u/.config/ccdeck/config.toml"},
		{"xdg relative is ignored", "rel/dir", "/home/u", "/home/u/.config/ccdeck/config.toml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", tt.xdg)
			t.Setenv("HOME", tt.home)
			got, err := DefaultPath()
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("DefaultPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadMissingFileGivesDefaults(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Errorf("Load of a missing file = %+v, want defaults", got)
	}
}

func TestLoadUsesDefaultPathWhenEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	write(t, filepath.Join(dir, "ccdeck", "config.toml"), "theme = \"dusk\"\n")
	got, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if got.Theme != "dusk" {
		t.Errorf("Theme = %q, want dusk", got.Theme)
	}
}

func TestLoadDirectoryIsAnError(t *testing.T) {
	_, err := Load(t.TempDir())
	if err == nil {
		t.Fatal("want an error for a directory")
	}
}

func TestParseValid(t *testing.T) {
	const src = `
theme = "mine"

[layout]
preview_ratio = 0.4
show_preview = false
live_panes = 6
live_layout = "grid"
group_by_project = true
pane_color_mode = "by-source"
pane_colors = ["#112233", "240"]

[layout.panes.list]
border = "#abc"

[layout.panes.live_1]
border = "#ff8800"
title = "#ffffff"
badge = "42"

[typography]
glyphs = "nerd"
borders = "sharp"
density = "comfortable"
tab_style = "bracket"
italic = false
markdown = false

[status_line]
enabled = false
show_resources = false
show_burn_rate = false
show_self_mem = true

[resume]
mode = "tmux-split"
claude = "/opt/bin/claude"
agy = "/opt/bin/agy"

[keys]
quit = ["q"]
fork = ["f", "ctrl+f"]

[themes.mine]
base = "ember"
accent = "#f80"
border = 240
text = "#FFFFFF"

[themes.other]
base = "mine"

[prices."model-x.1"]
input = 1.5
cache_read = 0.15
`
	got, err := parse([]byte(src), "test.toml")
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Theme: "mine",
		Layout: Layout{
			PreviewRatio:   0.4,
			ShowPreview:    false,
			LivePanes:      6,
			LiveLayout:     LiveGrid,
			GroupByProject: true,
			PaneColorMode:  PaneColorBySource,
			PaneColors:     []string{"#112233", "240"},
			Panes: map[string]PaneColors{
				"list":   {Border: "#abc"},
				"live_1": {Border: "#ff8800", Title: "#ffffff", Badge: "42"},
			},
		},
		Typography: Typography{
			Glyphs:   GlyphsNerd,
			Borders:  BordersSharp,
			Density:  DensityComfortable,
			TabStyle: TabBracket,
			Italic:   false,
			Markdown: false,
		},
		StatusLine: StatusLine{
			Enabled:       false,
			ShowResources: false,
			ShowBurnRate:  false,
			ShowSelfMem:   true,
		},
		Resume: Resume{Mode: "tmux-split", Claude: "/opt/bin/claude", Agy: "/opt/bin/agy"},
		Keys:   map[string][]string{"quit": {"q"}, "fork": {"f", "ctrl+f"}},
		Themes: map[string]Theme{
			"mine":  {Base: "ember", Colors: map[string]string{"accent": "#f80", "border": "240", "text": "#FFFFFF"}},
			"other": {Base: "mine", Colors: map[string]string{}},
		},
		Prices: map[string]Price{"model-x.1": {Input: 1.5, CacheRead: 0.15}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parse =\n%+v\nwant\n%+v", got, want)
	}
}

func TestParseAcceptsLongestThemeChain(t *testing.T) {
	src := "[themes.a]\nbase = \"b\"\n[themes.b]\nbase = \"c\"\n[themes.c]\nbase = \"d\"\n[themes.d]\nbase = \"e\"\n[themes.e]\nbase = \"ember\"\n"
	if _, err := parse([]byte(src), "test.toml"); err != nil {
		t.Fatalf("a chain of %d custom themes: %v", MaxThemeChain, err)
	}
}

func TestParsePartialKeepsDefaults(t *testing.T) {
	got, err := parse([]byte("[layout]\nlive_panes = 2\n"), "test.toml")
	if err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.Layout.LivePanes = 2
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parse = %+v, want %+v", got, want)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string // substrings the error must contain
	}{
		{"syntax", "theme = \n", []string{"test.toml", "line 1"}},
		{"unknown top-level key", "colour = \"x\"\n", []string{"test.toml", "unknown key colour"}},
		{"unknown nested key", "[layout]\npreview_ratoi = 0.5\n", []string{"unknown key layout.preview_ratoi"}},
		{"unknown price key", "[prices.\"m.1\"]\ninptu = 1\n", []string{`unknown key prices."m.1".inptu`}},
		{"wrong type", "[layout]\nlive_panes = \"four\"\n", []string{"test.toml", "live_panes"}},
		{"bad mode", "[resume]\nmode = \"sideways\"\n", []string{"test.toml", "resume.mode", `"sideways"`}},
		{"empty claude", "[resume]\nclaude = \" \"\n", []string{"resume.claude"}},
		{"empty agy", "[resume]\nagy = \"\"\n", []string{"resume.agy"}},
		{"blank agy", "[resume]\nagy = \" \"\n", []string{"resume.agy"}},
		{"ratio too big", "[layout]\npreview_ratio = 1.5\n", []string{"layout.preview_ratio"}},
		{"ratio too small", "[layout]\npreview_ratio = 0\n", []string{"layout.preview_ratio"}},
		{"ratio nan", "[layout]\npreview_ratio = nan\n", []string{"layout.preview_ratio"}},
		{"no panes", "[layout]\nlive_panes = 0\n", []string{"layout.live_panes"}},
		{"too many panes", "[layout]\nlive_panes = 17\n", []string{"layout.live_panes"}},
		{"empty key list", "[keys]\nquit = []\n", []string{"keys.quit", "at least one"}},
		{"blank key", "[keys]\nquit = [\"q\", \"\"]\n", []string{"keys.quit", "empty key"}},
		{"bad colour word", "[themes.t]\naccent = \"orange\"\n", []string{"themes.t.accent", `"orange"`}},
		{"bad colour hex length", "[themes.t]\naccent = \"#ff88\"\n", []string{"themes.t.accent"}},
		{"bad colour hex digit", "[themes.t]\naccent = \"#ggg\"\n", []string{"themes.t.accent"}},
		{"colour out of ansi range", "[themes.t]\naccent = 256\n", []string{"themes.t.accent", `"256"`}},
		{"negative ansi colour", "[themes.t]\naccent = -1\n", []string{"themes.t.accent"}},
		{"colour wrong type", "[themes.t]\naccent = true\n", []string{"themes.t.accent"}},
		{"base wrong type", "[themes.t]\nbase = 3\n", []string{"themes.t.base"}},
		{"blank base", "[themes.t]\nbase = \" \"\n", []string{"themes.t.base"}},
		{"theme cycle", "[themes.a]\nbase = \"b\"\n[themes.b]\nbase = \"a\"\n", []string{"themes.a.base", "ancestor"}},
		{"theme is its own base", "[themes.a]\nbase = \"a\"\n", []string{"themes.a.base", "ancestor"}},
		{"theme chain too deep", "[themes.a]\nbase = \"b\"\n[themes.b]\nbase = \"c\"\n[themes.c]\nbase = \"d\"\n[themes.d]\nbase = \"e\"\n[themes.e]\nbase = \"f\"\n[themes.f]\nbase = \"ember\"\n",
			[]string{"themes.a.base", "deeper than 5"}},
		{"negative price", "[prices.\"m.1\"]\noutput = -0.01\n", []string{`prices."m.1".output`}},
		{"nan price", "[prices.m]\ninput = nan\n", []string{"prices.m.input"}},
		{"infinite price", "[prices.m]\ncache_read = inf\n", []string{"prices.m.cache_read"}},
		{"bad live_layout", "[layout]\nlive_layout = \"spiral\"\n", []string{"layout.live_layout", `"spiral"`}},
		{"bad pane_color_mode", "[layout]\npane_color_mode = \"rainbow\"\n", []string{"layout.pane_color_mode", `"rainbow"`}},
		{"bad pane_colors entry", "[layout]\npane_colors = [\"#fff\", \"blue\"]\n", []string{"layout.pane_colors[1]", `"blue"`}},
		{"bad pane slot name", "[layout.panes.sidebar]\nborder = \"#fff\"\n", []string{"layout.panes.sidebar", "unknown pane slot"}},
		{"bad pane slot live_0", "[layout.panes.live_0]\nborder = \"#fff\"\n", []string{"layout.panes.live_0", "unknown pane slot"}},
		{"bad pane slot live_17", "[layout.panes.live_17]\nborder = \"#fff\"\n", []string{"layout.panes.live_17", "unknown pane slot"}},
		{"bad pane slot live_01", "[layout.panes.live_01]\nborder = \"#fff\"\n", []string{"layout.panes.live_01", "unknown pane slot"}},
		{"bad pane border color", "[layout.panes.preview]\nborder = \"red\"\n", []string{"layout.panes.preview.border", `"red"`}},
		{"bad pane title color", "[layout.panes.usage_summary]\ntitle = \"#12\"\n", []string{"layout.panes.usage_summary.title"}},
		{"bad pane badge color", "[layout.panes.usage_models]\nbadge = \"999\"\n", []string{"layout.panes.usage_models.badge"}},
		{"bad glyphs", "[typography]\nglyphs = \"emoji\"\n", []string{"typography.glyphs", `"emoji"`}},
		{"bad borders", "[typography]\nborders = \"double\"\n", []string{"typography.borders", `"double"`}},
		{"bad density", "[typography]\ndensity = \"spacious\"\n", []string{"typography.density", `"spacious"`}},
		{"bad tab_style", "[typography]\ntab_style = \"tabs\"\n", []string{"typography.tab_style", `"tabs"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse([]byte(tt.src), "test.toml")
			if err == nil {
				t.Fatal("want an error")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
		})
	}
}

func TestParseReportsEveryUnknownKey(t *testing.T) {
	_, err := parse([]byte("a = 1\nb = 2\n"), "test.toml")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, k := range []string{"unknown key a", "unknown key b"} {
		if !strings.Contains(err.Error(), k) {
			t.Errorf("error %q does not contain %q", err, k)
		}
	}
}

func TestValidColor(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"#fff", true},
		{"#FfF", true},
		{"#a1b2c3", true},
		{"0", true},
		{"7", true},
		{"255", true},
		{"256", false},
		{"-1", false},
		{"+5", false},
		{"", false},
		{"#", false},
		{"#ff", false},
		{"#ffff", false},
		{"#fffff", false},
		{"#fffffff", false},
		{"#12345g", false},
		{"fff", false},
		{"red", false},
		{"1.5", false},
		{"99999999999999999999", false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := validColor(tt.in); got != tt.want {
				t.Errorf("validColor(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestExampleIsTheDefaults(t *testing.T) {
	got, err := parse([]byte(Example()), "example")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, Default()) {
		t.Errorf("Example loads as %+v, want the defaults %+v", got, Default())
	}
}

// settingLine matches the commented-out settings in the example: "# [table]"
// and "# key = value". Prose lines must not look like either.
var settingLine = regexp.MustCompile(`^# (\[[^\]]+\]|[a-z0-9_]+ = .+)$`)

func TestExampleWithEverythingUncommentedLoads(t *testing.T) {
	var b strings.Builder
	n := 0
	for _, line := range strings.Split(Example(), "\n") {
		if m := settingLine.FindStringSubmatch(line); m != nil {
			line = m[1]
			n++
		}
		b.WriteString(line + "\n")
	}
	if n == 0 {
		t.Fatal("no commented-out settings found in the example")
	}
	got, err := parse([]byte(b.String()), "example")
	if err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	if got.Theme != "ember" {
		t.Errorf("Theme = %q, want ember", got.Theme)
	}
	if !reflect.DeepEqual(got.Keys["quit"], []string{"q", "ctrl+c"}) {
		t.Errorf("Keys[quit] = %v", got.Keys["quit"])
	}
	if got.Themes["mine"].Colors["accent"] != "#ff8800" || got.Themes["mine"].Base != "ember" {
		t.Errorf("Themes[mine] = %+v", got.Themes["mine"])
	}
	if got.Prices["example-model"].CacheWrite1h != 6.0 {
		t.Errorf("Prices[example-model] = %+v", got.Prices["example-model"])
	}
	if !reflect.DeepEqual(got.Layout.PaneColors, []string{"#ff8800", "#00aaff"}) {
		t.Errorf("Layout.PaneColors = %v", got.Layout.PaneColors)
	}
	if got.Layout.Panes["live_1"] != (PaneColors{Border: "#ff8800", Title: "#ffffff", Badge: "240"}) {
		t.Errorf("Layout.Panes[live_1] = %+v", got.Layout.Panes["live_1"])
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPriceTierKeys(t *testing.T) {
	src := "[prices.\"claude-x-1+fast\"]\ninput = 2\n[prices.\"claude-x-1+long\"]\ninput = 3\n[prices.\"claude-x-1+fast+long\"]\ninput = 4\n"
	got, err := parse([]byte(src), "test.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Prices) != 3 || got.Prices["claude-x-1+fast+long"].Input != 4 {
		t.Errorf("prices = %+v", got.Prices)
	}
	for _, bad := range []string{"claude-x-1+fsat", "claude-x-1+long+fast", "claude-x-1+", "+fast", "claude-x-1+fast+fast", "claude-x-1+unknown"} {
		_, err := parse([]byte("[prices.\""+bad+"\"]\ninput = 1\n"), "test.toml")
		if err == nil || !strings.Contains(err.Error(), `prices."`+bad+`"`) || !strings.Contains(err.Error(), "+fast") {
			t.Errorf("%q: err = %v, want the key named and the valid tiers listed", bad, err)
		}
	}
}

func TestAllValidEnumsAndPaneSlots(t *testing.T) {
	for _, m := range []string{ModeAuto, ModeTab, ModeSuspend, ModeTmuxWindow, ModeTmuxSplit} {
		cfg := Default()
		cfg.Resume.Mode = m
		if err := validate(cfg); err != nil {
			t.Errorf("mode %q: %v", m, err)
		}
	}
	for _, l := range []string{LiveAuto, LiveGrid, LiveColumns, LiveRows, LiveMainSide} {
		cfg := Default()
		cfg.Layout.LiveLayout = l
		if err := validate(cfg); err != nil {
			t.Errorf("live_layout %q: %v", l, err)
		}
	}
	for _, pm := range []string{PaneColorPalette, PaneColorBySource, PaneColorByProject, PaneColorUniform} {
		cfg := Default()
		cfg.Layout.PaneColorMode = pm
		if err := validate(cfg); err != nil {
			t.Errorf("pane_color_mode %q: %v", pm, err)
		}
	}
	for _, g := range []string{GlyphsUnicode, GlyphsNerd, GlyphsASCII} {
		cfg := Default()
		cfg.Typography.Glyphs = g
		if err := validate(cfg); err != nil {
			t.Errorf("glyphs %q: %v", g, err)
		}
	}
	for _, b := range []string{BordersRounded, BordersSharp, BordersThick, BordersMinimal} {
		cfg := Default()
		cfg.Typography.Borders = b
		if err := validate(cfg); err != nil {
			t.Errorf("borders %q: %v", b, err)
		}
	}
	for _, d := range []string{DensityCompact, DensityComfortable} {
		cfg := Default()
		cfg.Typography.Density = d
		if err := validate(cfg); err != nil {
			t.Errorf("density %q: %v", d, err)
		}
	}
	for _, ts := range []string{TabUnderline, TabPill, TabBracket} {
		cfg := Default()
		cfg.Typography.TabStyle = ts
		if err := validate(cfg); err != nil {
			t.Errorf("tab_style %q: %v", ts, err)
		}
	}

	slots := []string{"list", "preview", "usage_summary", "usage_models", "live_1", "live_8", "live_16"}
	for _, slot := range slots {
		cfg := Default()
		cfg.Layout.Panes[slot] = PaneColors{Border: "#123456"}
		if err := validate(cfg); err != nil {
			t.Errorf("slot %q: %v", slot, err)
		}
	}
}

func TestParsePartialInheritsBoolDefaults(t *testing.T) {
	// Legacy config omitting show_preview, [typography], and [status_line].
	src := `
[layout]
preview_ratio = 0.65

[resume]
mode = "tab"
`
	got, err := parse([]byte(src), "legacy.toml")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Layout.ShowPreview {
		t.Error("ShowPreview = false, want default true")
	}
	if got.Layout.LiveLayout != LiveAuto || got.Layout.PaneColorMode != PaneColorPalette {
		t.Errorf("Layout defaults lost: %+v", got.Layout)
	}
	if !got.Typography.Italic || !got.Typography.Markdown {
		t.Errorf("Typography bool defaults lost: %+v", got.Typography)
	}
	if !got.StatusLine.Enabled || !got.StatusLine.ShowResources || !got.StatusLine.ShowBurnRate || got.StatusLine.ShowSelfMem {
		t.Errorf("StatusLine defaults lost: %+v", got.StatusLine)
	}
	if got.Resume.Mode != ModeTab {
		t.Errorf("Resume.Mode = %q, want tab", got.Resume.Mode)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nested", "config.toml")
		want := Default()
		if err := Save(path, want); err != nil {
			t.Fatal(err)
		}
		got, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("round-trip Default =\n%+v\nwant\n%+v", got, want)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("file perm = %o, want 0600", perm)
		}
		entries, err := os.ReadDir(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "config.toml" {
			t.Errorf("unexpected directory entries after atomic save: %v", entries)
		}
	})

	t.Run("full custom config", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.toml")
		want := Config{
			Theme: "mine",
			Layout: Layout{
				PreviewRatio:   0.7,
				ShowPreview:    false,
				LivePanes:      8,
				LiveLayout:     LiveMainSide,
				GroupByProject: true,
				PaneColorMode:  PaneColorByProject,
				PaneColors:     []string{"#112233", "#abcdef", "202"},
				Panes: map[string]PaneColors{
					"list":          {Border: "#111", Title: "#222"},
					"usage_summary": {Badge: "240"},
					"live_16":       {Border: "#ff00ff", Title: "#00ff00", Badge: "15"},
				},
			},
			Typography: Typography{
				Glyphs:   GlyphsASCII,
				Borders:  BordersMinimal,
				Density:  DensityComfortable,
				TabStyle: TabUnderline,
				Italic:   false,
				Markdown: false,
			},
			StatusLine: StatusLine{
				Enabled:       false,
				ShowResources: false,
				ShowBurnRate:  false,
				ShowSelfMem:   true,
			},
			Resume: Resume{
				Mode:   ModeTab,
				Claude: "/usr/local/bin/claude",
				Agy:    "/usr/local/bin/agy",
			},
			Keys: map[string][]string{
				"quit": {"q", "ctrl+c"},
				"help": {"?"},
			},
			Themes: map[string]Theme{
				"mine": {
					Base:   "ember",
					Colors: map[string]string{"accent": "#ff8800", "border": "240"},
				},
				"bare": {
					Base:   "mine",
					Colors: map[string]string{},
				},
			},
			Prices: map[string]Price{
				"claude-sonnet-4-6+fast": {
					Input:        3.0,
					Output:       15.0,
					CacheRead:    0.3,
					CacheWrite5m: 3.75,
					CacheWrite1h: 6.0,
				},
			},
		}

		if err := Save(path, want); err != nil {
			t.Fatal(err)
		}
		got, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("round-trip custom =\n%+v\nwant\n%+v", got, want)
		}
	})

	t.Run("empty path uses DefaultPath", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		want := Default()
		want.Theme = "paper"
		if err := Save("", want); err != nil {
			t.Fatal(err)
		}
		got, err := Load("")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("round-trip DefaultPath = %+v, want %+v", got, want)
		}
	})

	t.Run("invalid config is not written", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.toml")
		orig := Default()
		orig.Theme = "ember"
		if err := Save(path, orig); err != nil {
			t.Fatal(err)
		}

		bad := Default()
		bad.Layout.LiveLayout = "invalid"
		err := Save(path, bad)
		if err == nil || !strings.Contains(err.Error(), "layout.live_layout") {
			t.Fatalf("err = %v, want layout.live_layout error", err)
		}

		got, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, orig) {
			t.Errorf("existing file modified on invalid Save: %+v, want %+v", got, orig)
		}
	})
}

func TestLoadRejectsOversizedFileAndAllowsSymlink(t *testing.T) {
	t.Run("oversized file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "huge.toml")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(maxConfigBytes + 1); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}

		_, err = Load(path)
		if err == nil {
			t.Fatal("want an error for oversized config file")
		}
		if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "exceeds maximum size") {
			t.Errorf("err = %v, want path and size error", err)
		}
	})

	t.Run("symlink to regular dotfile", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "dotfiles", "ccdeck.toml")
		write(t, target, "theme = \"ember\"\n")
		link := filepath.Join(dir, "config.toml")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}

		got, err := Load(link)
		if err != nil {
			t.Fatalf("Load(symlink) failed: %v", err)
		}
		if got.Theme != "ember" {
			t.Errorf("Theme = %q, want ember", got.Theme)
		}
	})
}
