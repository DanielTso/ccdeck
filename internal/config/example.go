package config

// Example returns a commented example config file. Everything active in it is
// the default; the commented-out lines show what can be changed.
func Example() string {
	return exampleFile
}

// exampleFile keeps its commented-out settings in the form "# key = value" or
// "# [table]" and its prose in any other form, so that a test can uncomment
// the settings and check they load.
const exampleFile = `# ccdeck configuration.
# Every setting is optional. Unknown keys are an error, so typos are caught.

# Colour theme: a built-in name, or the name of a table under [themes].
# Unset, ccdeck picks a light or dark theme from your terminal background.
# theme = "ember"

[layout]
# Share of the screen width given to the preview pane, from 0.2 to 0.8.
preview_ratio = 0.55
# Show the preview pane in the list view.
show_preview = true
# Panes in the live grid, from 1 to 16.
live_panes = 4
# Live grid arrangement: auto, grid, columns, rows or main-side.
live_layout = "auto"
# Group the session list by project.
group_by_project = false
# How live panes pick colours: palette, by-source, by-project or uniform.
pane_color_mode = "palette"
# Optional custom palette colours for pane_color_mode "palette" (#rgb, #rrggbb or ANSI 0..255).
# pane_colors = ["#ff8800", "#00aaff"]

# Optional per-pane colour overrides (border, title, badge).
# Valid pane slots: list, preview, usage_summary, usage_models, live_1..live_16.
# [layout.panes.live_1]
# border = "#ff8800"
# title = "#ffffff"
# badge = "240"

[typography]
# Icon set: unicode, nerd or ascii.
glyphs = "unicode"
# Border style: rounded, sharp, thick or minimal.
borders = "rounded"
# Spacing density: compact or comfortable.
density = "compact"
# Tab header style: underline, pill or bracket.
tab_style = "pill"
# Allow italic text where the theme uses it.
italic = true
# Render markdown in session transcripts.
markdown = true

[status_line]
# Enable the status line section.
enabled = true
# Show CPU and memory resource indicators.
show_resources = true
# Show token and cost burn rate.
show_burn_rate = true
# Show ccdeck's own memory usage.
show_self_mem = false

[resume]
# How a session is opened: auto, tab, suspend, tmux-window or tmux-split.
# auto uses a new tmux window inside tmux, a native terminal tab when detected, and suspends ccdeck otherwise.
mode = "auto"
# The claude binary: a name looked up on PATH, or a full path.
claude = "claude"
# The agy binary: a name looked up on PATH, or a full path.
agy = "agy"

# Key bindings. Each action takes a list of keys; actions you leave out keep
# their defaults. Press ? in ccdeck to see the actions.
# [keys]
# quit = ["q", "ctrl+c"]

# A custom theme starts from a built-in or custom theme and overrides colour
# tokens. Colours are "#rgb", "#rrggbb" or an ANSI number from 0 to 255.
# [themes.mine]
# base = "ember"
# accent = "#ff8800"

# Price overrides in dollars per million tokens, used to estimate cost when
# Claude Code did not record one. Add one table per model id; a model id
# ending in +fast, +long or +fast+long prices that model's fast-mode or
# long-prompt usage, which otherwise has the rates in Claude Code's cache.
# [prices."example-model"]
# input = 3.0
# output = 15.0
# cache_read = 0.3
# cache_write_5m = 3.75
# cache_write_1h = 6.0
`
