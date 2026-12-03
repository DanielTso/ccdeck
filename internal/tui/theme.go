package tui

import (
	"fmt"
	"image/color"
	"maps"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
)

// theme is a palette of semantic colour tokens. Views never use colours
// directly: every style is derived from a theme in newStyles.
type theme struct {
	name string
	dark bool

	background    color.Color
	surface       color.Color // selected rows, overlays
	border        color.Color // rules, separators, empty gauge cells
	borderFocused color.Color
	text          color.Color
	muted         color.Color
	accent        color.Color

	busy, idle, waiting, ended, unknown color.Color
	err                                 color.Color

	gaugeLow, gaugeMid, gaugeHigh color.Color

	panePalette [8]color.Color
}

// tokens maps token names, as written in a config file, to the fields.
func (t *theme) tokens() map[string]*color.Color {
	return map[string]*color.Color{
		"background":     &t.background,
		"surface":        &t.surface,
		"border":         &t.border,
		"border_focused": &t.borderFocused,
		"text":           &t.text,
		"muted":          &t.muted,
		"accent":         &t.accent,
		"busy":           &t.busy,
		"idle":           &t.idle,
		"waiting":        &t.waiting,
		"ended":          &t.ended,
		"unknown":        &t.unknown,
		"error":          &t.err,
		"gauge_low":      &t.gaugeLow,
		"gauge_mid":      &t.gaugeMid,
		"gauge_high":     &t.gaugeHigh,
		"pane_1":         &t.panePalette[0],
		"pane_2":         &t.panePalette[1],
		"pane_3":         &t.panePalette[2],
		"pane_4":         &t.panePalette[3],
		"pane_5":         &t.panePalette[4],
		"pane_6":         &t.panePalette[5],
		"pane_7":         &t.panePalette[6],
		"pane_8":         &t.panePalette[7],
	}
}

// ThemeTokens lists the colour token names a ThemeSpec may set.
// Custom themes may also override pane_1..pane_8.
func ThemeTokens() []string {
	var t theme
	var keys []string
	for k := range t.tokens() {
		if !strings.HasPrefix(k, "pane_") {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

// BuiltinThemes lists the names of the built-in themes, the default dark
// theme first.
func BuiltinThemes() []string {
	names := make([]string, len(builtins))
	for i, t := range builtins {
		names[i] = t.name
	}
	return names
}

var rgb = lipgloss.Color

var builtins = []theme{
	{
		name: "ember", dark: true,
		background: rgb("#1b1917"), surface: rgb("#2a2724"), border: rgb("#544d46"), borderFocused: rgb("#a39a91"),
		text: rgb("#e8e4df"), muted: rgb("#968d84"), accent: rgb("#f0a35e"),
		busy: rgb("#7fb0e8"), idle: rgb("#9bb59a"), waiting: rgb("#ff7a66"), ended: rgb("#7d756d"), unknown: rgb("#c7a6e0"),
		err:      rgb("#f2675a"),
		gaugeLow: rgb("#8fb08e"), gaugeMid: rgb("#e3b55b"), gaugeHigh: rgb("#f2675a"),
		panePalette: [8]color.Color{
			rgb("#f0a35e"), rgb("#7fb0e8"), rgb("#9bb59a"), rgb("#c7a6e0"),
			rgb("#e3b55b"), rgb("#f48978"), rgb("#6fc5b4"), rgb("#d99ec9"),
		},
	},
	{
		name: "tidepool", dark: true,
		background: rgb("#0f1820"), surface: rgb("#18242f"), border: rgb("#384b5c"), borderFocused: rgb("#86a8c2"),
		text: rgb("#d9e2e9"), muted: rgb("#8094a5"), accent: rgb("#5fc7b8"),
		busy: rgb("#82b6ea"), idle: rgb("#93b39e"), waiting: rgb("#f4a05a"), ended: rgb("#617281"), unknown: rgb("#b9a1de"),
		err:      rgb("#ec6f6f"),
		gaugeLow: rgb("#5fc7b8"), gaugeMid: rgb("#e7c66b"), gaugeHigh: rgb("#ec6f6f"),
		panePalette: [8]color.Color{
			rgb("#5fc7b8"), rgb("#82b6ea"), rgb("#f4a05a"), rgb("#b9a1de"),
			rgb("#93b39e"), rgb("#e7c66b"), rgb("#ec7e9a"), rgb("#7cd5e0"),
		},
	},
	{
		name: "paper", dark: false,
		background: rgb("#f6f3ee"), surface: rgb("#e8e3da"), border: rgb("#bcb3a4"), borderFocused: rgb("#6b6258"),
		text: rgb("#2a2621"), muted: rgb("#6e665d"), accent: rgb("#b0520e"),
		busy: rgb("#2c5fae"), idle: rgb("#3f7442"), waiting: rgb("#c23a12"), ended: rgb("#7b7369"), unknown: rgb("#7646a6"),
		err:      rgb("#b3221c"),
		gaugeLow: rgb("#3f7442"), gaugeMid: rgb("#9a6408"), gaugeHigh: rgb("#b3221c"),
		panePalette: [8]color.Color{
			rgb("#b0520e"), rgb("#2c5fae"), rgb("#3f7442"), rgb("#7646a6"),
			rgb("#9a6408"), rgb("#1f7a7a"), rgb("#a8385d"), rgb("#4f6478"),
		},
	},
	{
		name: "contrast", dark: true,
		background: rgb("#000000"), surface: rgb("#262626"), border: rgb("#8a8a8a"), borderFocused: rgb("#ffffff"),
		text: rgb("#ffffff"), muted: rgb("#d0d0d0"), accent: rgb("#ffd75f"),
		busy: rgb("#5fd7ff"), idle: rgb("#5fff87"), waiting: rgb("#ff5f5f"), ended: rgb("#bcbcbc"), unknown: rgb("#ff87ff"),
		err:      rgb("#ff5f5f"),
		gaugeLow: rgb("#5fff87"), gaugeMid: rgb("#ffd75f"), gaugeHigh: rgb("#ff5f5f"),
		panePalette: [8]color.Color{
			rgb("#ffd75f"), rgb("#5fd7ff"), rgb("#5fff87"), rgb("#ff87ff"),
			rgb("#ffaf5f"), rgb("#5fffff"), rgb("#ffff5f"), rgb("#87afff"),
		},
	},
	{
		name: "tokyo-night", dark: true,
		background: rgb("#1a1b26"), surface: rgb("#24283b"), border: rgb("#3b4261"), borderFocused: rgb("#7aa2f7"),
		text: rgb("#c0caf5"), muted: rgb("#787c99"), accent: rgb("#7aa2f7"),
		busy: rgb("#7dcfff"), idle: rgb("#9ece6a"), waiting: rgb("#e0af68"), ended: rgb("#565f89"), unknown: rgb("#bb9af7"),
		err:      rgb("#f7768e"),
		gaugeLow: rgb("#9ece6a"), gaugeMid: rgb("#e0af68"), gaugeHigh: rgb("#f7768e"),
		panePalette: [8]color.Color{
			rgb("#7aa2f7"), rgb("#bb9af7"), rgb("#7dcfff"), rgb("#9ece6a"),
			rgb("#e0af68"), rgb("#f7768e"), rgb("#73daca"), rgb("#ff9e64"),
		},
	},
	{
		name: "catppuccin-mocha", dark: true,
		background: rgb("#1e1e2e"), surface: rgb("#313244"), border: rgb("#585b70"), borderFocused: rgb("#b4befe"),
		text: rgb("#cdd6f4"), muted: rgb("#a6adc8"), accent: rgb("#cba6f7"),
		busy: rgb("#89b4fa"), idle: rgb("#a6e3a1"), waiting: rgb("#fab387"), ended: rgb("#6c7086"), unknown: rgb("#f5c2e7"),
		err:      rgb("#f38ba8"),
		gaugeLow: rgb("#a6e3a1"), gaugeMid: rgb("#f9e2af"), gaugeHigh: rgb("#f38ba8"),
		panePalette: [8]color.Color{
			rgb("#cba6f7"), rgb("#89b4fa"), rgb("#a6e3a1"), rgb("#fab387"),
			rgb("#94e2d5"), rgb("#f38ba8"), rgb("#f9e2af"), rgb("#f5c2e7"),
		},
	},
	{
		name: "gruvbox-dark", dark: true,
		background: rgb("#282828"), surface: rgb("#3c3836"), border: rgb("#665c54"), borderFocused: rgb("#ebdbb2"),
		text: rgb("#ebdbb2"), muted: rgb("#a89984"), accent: rgb("#fe8019"),
		busy: rgb("#83a598"), idle: rgb("#b8bb26"), waiting: rgb("#fabd2f"), ended: rgb("#928374"), unknown: rgb("#d3869b"),
		err:      rgb("#fb4934"),
		gaugeLow: rgb("#b8bb26"), gaugeMid: rgb("#fabd2f"), gaugeHigh: rgb("#fb4934"),
		panePalette: [8]color.Color{
			rgb("#fe8019"), rgb("#83a598"), rgb("#b8bb26"), rgb("#d3869b"),
			rgb("#fabd2f"), rgb("#8ec07c"), rgb("#fb4934"), rgb("#d79921"),
		},
	},
	{
		name: "dracula", dark: true,
		background: rgb("#282a36"), surface: rgb("#44475a"), border: rgb("#6272a4"), borderFocused: rgb("#bd93f9"),
		text: rgb("#f8f8f2"), muted: rgb("#9aa4c7"), accent: rgb("#bd93f9"),
		busy: rgb("#8be9fd"), idle: rgb("#50fa7b"), waiting: rgb("#ffb86c"), ended: rgb("#6272a4"), unknown: rgb("#ff79c6"),
		err:      rgb("#ff5555"),
		gaugeLow: rgb("#50fa7b"), gaugeMid: rgb("#f1fa8c"), gaugeHigh: rgb("#ff5555"),
		panePalette: [8]color.Color{
			rgb("#bd93f9"), rgb("#8be9fd"), rgb("#50fa7b"), rgb("#ff79c6"),
			rgb("#ffb86c"), rgb("#f1fa8c"), rgb("#ff5555"), rgb("#a4ffff"),
		},
	},
	{
		name: "nord", dark: true,
		background: rgb("#2e3440"), surface: rgb("#3b4252"), border: rgb("#4c566a"), borderFocused: rgb("#88c0d0"),
		text: rgb("#eceff4"), muted: rgb("#9aa5b8"), accent: rgb("#88c0d0"),
		busy: rgb("#81a1c1"), idle: rgb("#a3be8c"), waiting: rgb("#ebcb8b"), ended: rgb("#616e88"), unknown: rgb("#b48ead"),
		err:      rgb("#bf616a"),
		gaugeLow: rgb("#a3be8c"), gaugeMid: rgb("#ebcb8b"), gaugeHigh: rgb("#bf616a"),
		panePalette: [8]color.Color{
			rgb("#88c0d0"), rgb("#81a1c1"), rgb("#a3be8c"), rgb("#b48ead"),
			rgb("#ebcb8b"), rgb("#d08770"), rgb("#8fbcbb"), rgb("#bf616a"),
		},
	},
	{
		name: "rose-pine", dark: true,
		background: rgb("#191724"), surface: rgb("#26233a"), border: rgb("#524f67"), borderFocused: rgb("#ebbcba"),
		text: rgb("#e0def4"), muted: rgb("#908caa"), accent: rgb("#ebbcba"),
		busy: rgb("#9ccfd8"), idle: rgb("#31748f"), waiting: rgb("#f6c177"), ended: rgb("#6e6a86"), unknown: rgb("#c4a7e7"),
		err:      rgb("#eb6f92"),
		gaugeLow: rgb("#9ccfd8"), gaugeMid: rgb("#f6c177"), gaugeHigh: rgb("#eb6f92"),
		panePalette: [8]color.Color{
			rgb("#ebbcba"), rgb("#c4a7e7"), rgb("#9ccfd8"), rgb("#f6c177"),
			rgb("#eb6f92"), rgb("#31748f"), rgb("#ea9a97"), rgb("#a7c080"),
		},
	},
	{
		name: "catppuccin-latte", dark: false,
		background: rgb("#eff1f5"), surface: rgb("#dce0e8"), border: rgb("#acb0be"), borderFocused: rgb("#7287fd"),
		text: rgb("#4c4f69"), muted: rgb("#6c6f85"), accent: rgb("#8839ef"),
		busy: rgb("#1e66f5"), idle: rgb("#40a02b"), waiting: rgb("#fe640b"), ended: rgb("#8c8fa1"), unknown: rgb("#ea76cb"),
		err:      rgb("#d20f39"),
		gaugeLow: rgb("#40a02b"), gaugeMid: rgb("#df8e1d"), gaugeHigh: rgb("#d20f39"),
		panePalette: [8]color.Color{
			rgb("#8839ef"), rgb("#1e66f5"), rgb("#40a02b"), rgb("#fe640b"),
			rgb("#179299"), rgb("#d20f39"), rgb("#df8e1d"), rgb("#dd7878"),
		},
	},
	{
		name: "solarized-light", dark: false,
		background: rgb("#fdf6e3"), surface: rgb("#eee8d5"), border: rgb("#b8b09c"), borderFocused: rgb("#268bd2"),
		text: rgb("#586e75"), muted: rgb("#839496"), accent: rgb("#268bd2"),
		busy: rgb("#268bd2"), idle: rgb("#859900"), waiting: rgb("#cb4b16"), ended: rgb("#93a1a1"), unknown: rgb("#6c71c4"),
		err:      rgb("#dc322f"),
		gaugeLow: rgb("#859900"), gaugeMid: rgb("#b58900"), gaugeHigh: rgb("#dc322f"),
		panePalette: [8]color.Color{
			rgb("#268bd2"), rgb("#2aa198"), rgb("#859900"), rgb("#cb4b16"),
			rgb("#6c71c4"), rgb("#d33682"), rgb("#b58900"), rgb("#dc322f"),
		},
	},
}

const (
	defaultDarkTheme  = "ember"
	defaultLightTheme = "paper"
)

func builtin(name string) (theme, bool) {
	for _, t := range builtins {
		if t.name == name {
			return t, true
		}
	}
	return theme{}, false
}

// MaxThemeChain is the most custom themes one chain of bases may hold, the
// theme itself included. The config validator enforces the same limit.
const MaxThemeChain = 5

// resolveThemes returns every available theme, built-ins first and then the
// custom ones sorted by name.
func resolveThemes(custom map[string]ThemeSpec) ([]theme, error) {
	all := slices.Clone(builtins)
	for _, name := range slices.Sorted(maps.Keys(custom)) {
		if _, clash := builtin(name); clash {
			return nil, optionErr("themes."+name, "custom theme %q has the name of a built-in theme", name)
		}
		t, err := resolveCustom(name, custom)
		if err != nil {
			return nil, err
		}
		all = append(all, t)
	}
	return all, nil
}

// resolveCustom builds one custom theme by following its chain of bases down
// to a built-in and applying each theme's colours on the way back up. A base
// is a custom theme when one has that name, else a built-in. A cycle, an
// unknown base and a chain longer than MaxThemeChain are errors that name the
// key at fault.
func resolveCustom(name string, custom map[string]ThemeSpec) (theme, error) {
	chain := []string{name}
	var t theme
	for cur := name; ; {
		base := custom[cur].Base
		if base == "" {
			base = defaultDarkTheme
		}
		if _, isCustom := custom[base]; isCustom {
			if i := slices.Index(chain, base); i >= 0 {
				return theme{}, optionErr("themes."+cur+".base", "theme %q: base %q is part of a cycle (%s)",
					cur, base, strings.Join(append(slices.Clone(chain[i:]), base), " -> "))
			}
			if len(chain) >= MaxThemeChain {
				return theme{}, optionErr("themes."+name+".base",
					"theme %q: its chain of bases is deeper than %d custom themes (%s -> %s ...)",
					name, MaxThemeChain, strings.Join(chain, " -> "), base)
			}
			chain = append(chain, base)
			cur = base
			continue
		}
		b, ok := builtin(base)
		if !ok {
			return theme{}, optionErr("themes."+cur+".base",
				"theme %q: base %q is neither a custom theme nor a built-in theme (built-ins: %s)",
				cur, base, strings.Join(BuiltinThemes(), ", "))
		}
		t = b
		break
	}
	for _, n := range slices.Backward(chain) {
		var err error
		if t, err = customTheme(n, custom[n], t); err != nil {
			return theme{}, err
		}
	}
	return t, nil
}

// customTheme returns base renamed to name with the spec's colours applied.
func customTheme(name string, spec ThemeSpec, t theme) (theme, error) {
	t.name = name
	tokens := t.tokens()
	for _, tok := range slices.Sorted(maps.Keys(spec.Colors)) {
		field, ok := tokens[tok]
		if !ok {
			return theme{}, optionErr("themes."+name+"."+tok, "theme %q: unknown colour token %q (have %s)",
				name, tok, strings.Join(ThemeTokens(), ", "))
		}
		col, err := parseColor(spec.Colors[tok])
		if err != nil {
			return theme{}, &OptionError{Key: "themes." + name + "." + tok, Err: fmt.Errorf("theme %q: %s: %w", name, tok, err)}
		}
		*field = col
	}
	return t, nil
}

func parseColor(s string) (color.Color, error) {
	if hex, ok := strings.CutPrefix(s, "#"); ok {
		if len(hex) == 3 || len(hex) == 6 {
			if _, err := strconv.ParseUint(hex, 16, 32); err == nil {
				return lipgloss.Color(s), nil
			}
		}
		return nil, fmt.Errorf("bad colour %q: want #rgb or #rrggbb", s)
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 0 && n <= 255 {
		return lipgloss.Color(s), nil
	}
	return nil, fmt.Errorf("bad colour %q: want #rrggbb or 0 to 255", s)
}
