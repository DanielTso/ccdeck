# ccdeck — Project Brief

## 1. Product Vision & Purpose

**`ccdeck`** is a fast, keyboard-and-mouse-friendly, read-only terminal control deck (Go + Bubble Tea v2) for developers running multiple AI coding agents across projects. It unifies **Claude Code** (`~/.claude`) and **Antigravity CLI** (`~/.gemini/antigravity-cli`) into one live workspace where operators can monitor concurrent sessions and their real-time OS/token resource footprint, inspect multiple transcripts and Markdown artifacts side-by-side in tabs, customize themes/typography/per-pane colors, and open or resume sessions in new tabs without disrupting their active view.

## 2. Non-Negotiable Invariants

1. **Strictly read-only on agent state**: Never write to, lock, or mutate `~/.claude`, `~/.gemini/antigravity-cli`, or user project repositories. Process resource inspection (`/proc` / `ps`) is strictly read-only. (Writing to `$XDG_CACHE_HOME/ccdeck` and explicit user-saved `$XDG_CONFIG_HOME/ccdeck/config.toml` is permitted.)
2. **Offline by default**: Zero background network calls or telemetry. Only explicit `ccdeck update` contacts GitHub Releases over HTTPS with SHA-256 verification.
3. **Hostile-input & execution safety**: Pre-open `Lstat` regular-file checks, bounded file/line reads, control-character sanitization, and direct `exec.Command` argv vectors (never `sh -c` shell interpolation — including when spawning new terminal tabs).
4. **Strict package boundaries**: `internal/core` imports Go stdlib only; `internal/tui` imports `internal/core` only; `internal/claude` and `internal/agy` remain completely independent of each other.
5. **Accessibility beyond colour & font**: Focus (`┏` heavy border + `▶`), waiting-on-user (`╔` double border), and status indicators remain distinguishable on `NO_COLOR` and basic ASCII terminals regardless of theme, per-pane color, or Nerd Font setting.

## 3. Core Capabilities (`v0.4.0`)

1. **Themes & Distinct Per-Pane Colors**: 12 curated built-in themes (9 dark + 3 light), `[themes.<name>]` inheritance, interactive Theme & Settings overlay (`,`), and distinct per-pane colors (`palette`, `by-source`, `by-project`, `uniform`, plus per-slot `[layout.panes.<slot>]` overrides).
2. **Terminal Typography & Built-in Markdown Reader**: Configurable glyph vocabularies (`unicode`, `nerd`, `ascii`), border weights (`rounded`, `sharp`, `thick`, `minimal`), spatial density (`compact`, `comfortable`), tab styles (`underline`, `pill`, `bracket`), italic thinking/timestamps, tabular non-jittering numbers, and a theme-aware Markdown & code-fence renderer for both transcripts and `.md` files.
3. **Interactive Pane Layout Controls**: Split resizing (`{` / `}`), preview toggle (`P`), `2 Live` layout presets (`L`: `auto`, `grid`, `columns`, `rows`, `main-side`), pane pinning (`m`), and pane swapping (`<` / `>`).
4. **Live Resource Status Line**: Process-tree CPU %, RSS memory, and child process count for live `claude` and `agy` sessions alongside rolling token burn rate (`tok/min`), context %, and rate limits — displayed in a toggleable bottom telemetry status bar (`B`) and per-pane strips.
5. **Non-Destructive Tabbed Session Opening**:
   - **In-TUI Multi-Tab Bar**: Opening (`o` / double-click) sessions, subagents, or `.md` files opens each in its own persistent tab (`4..9`, clickable header + `×` close) without clobbering other open tabs.
   - **External Terminal Tab Launching (`ModeTab`)**: Resuming or starting an agent opens a new `tmux` window or native terminal tab (`Windows Terminal`/WSL, `WezTerm`, `Kitty`, GUI Linux terminals) instead of hijacking `ccdeck`'s terminal tab.
6. **Workflow Polish**: Subagent transcript drill-down, macOS live `agy` detection, Gemini context-window catalog, OSC 52 clipboard yank (`y`), `ccdeck show --markdown`, and shell completions (`bash`/`zsh`/`fish`/`powershell`).
