# Changelog

All notable changes to this project are documented here.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.4.1] - 2026-12-06

### Added

- **Automated package-boundary test** (`arch_test.go`): Enforces all `internal/` import boundaries in `go test ./...`, including a planted-violation check and verification against unregistered `internal/` packages.
- **macOS tmux Focus parent-PID lookup** (`internal/launch/proc_darwin.go`, `internal/launch/proc_linux.go`, `internal/launch/proc_other.go`): Enables focusing live `claude` and `agy` child processes inside tmux panes on macOS via direct-argv `ps`, alongside Linux `/proc`.
- **Recorded VHS demo** (`docs/demo.tape`, `docs/demo.gif`) embedded in `README.md`.
- **Demo subagent transcripts** (`internal/demo/`): Pressing `A` in `ccdeck --demo` now opens realistic subagent conversation transcripts instead of returning an unknown-session error.

### Fixed

- **Pre-open regular-file and bounded-read hardening** (`internal/claude/`, `internal/index/`, `internal/meter/`, `internal/config/`, `internal/agy/`, `internal/procres/`):
  - Added pre-open `os.Lstat`, post-open `f.Stat` with `os.SameFile`, and regular-file checks across `claude.OpenRegular`, `claude.ReadFileBounded`, `claude.ReadRegistry`, `claude.Tailer`, `claude.procChecker`, `index` cache/session/history/watch loaders, `meter.Read`, `agy.openRegular`, and `procres` Linux `/proc` reads to prevent FIFO open hangs and symlink escapes.
  - Bounded `claude.Tailer` and `claude.RestoreAccumulator` line reads (`16 MiB` max line) and `index.loadCache` (`64 MiB`) and `config.Load` (`1 MiB`, allowing regular symlinked dotfiles while rejecting FIFOs and special files).
- **TUI crash panics and Markdown path confinement** (`internal/tui/`):
  - Fixed panics in `usageView.sessionTable` on short terminals (`h < 5`), `sessionsView.renderPreview` on narrow tall terminals (`w <= 2`), and `transcriptView` `reveal`/`toggle` when `t.w <= 0`.
  - Confined relative `.md` links in `extractMarkdownPaths` inside `projectDir` across `..` traversal and intermediate directory symlinks.
  - Fixed wide CJK/Unicode overflow in `truncateLeft`, blank `Theme` label on `autoTheme` and stale scroll offsets in the Settings overlay, active open-tab hiding on narrow headers, unsanitized session/entry metadata fields, right/middle-click handling, debounce cache-hit reloads, and tiny-height screen clipping.
- **Process CPU sampling and watcher reliability** (`internal/procres/`, `internal/agy/`, `internal/index/`):
  - Keyed Linux process-tree CPU baselines by `(pid, startTime)` so exiting busy child processes no longer zero out surviving CPU% and PID reuse resets stale baselines; excluded macOS zombie processes from `ProcCount`.
  - Split `internal/agy/watch.go` out of `store.go`, stopped redundant per-scan `addWatches()` calls and recursive watches on non-transcript artifact subtrees, re-added watches on `fsnotify.ErrEventOverflow`, retained cached sessions across transient read errors, and emitted `EntriesChanged` for subagent transcripts.
  - Rejected corrupted `index` cache entries with `Offset <= 0` or `FP == 0`, triggered sweeps on deleted/renamed project directories, and re-watched recreated `meterDir` inodes.
- **CLI, installer, and demo determinism** (`cmd/`, `install.sh`, `internal/demo/`):
  - Fixed `install.sh` signal traps so `SIGINT` and `SIGTERM` clean up the temp directory and terminate with the signal instead of continuing execution.
  - Serialized `SaveSettings` read-modify-write in `cmd/app.go` with a mutex, fixed `ccdeck statusline` narrow model-only truncation, prevented `ccdeck update` from downgrading newer SemVer or `git describe` ahead-of-tag builds unless `--version` is passed, made `shortID` rune-safe for multi-byte UTF-8 IDs, allowed `ccdeck doctor` to finish both Claude and Antigravity sections when `HOME` is unset, and sorted usage map keys in `internal/demo` for deterministic cost summation.

### Changed

- Updated CI (`.github/workflows/ci.yml`) and `Makefile` to run `go test -count=1 -race -cover ./...` plus Linux, macOS (`GOOS=darwin`), and FreeBSD (`GOOS=freebsd`) builds.
- Synced `docs/ARCHITECTURE.md`, `docs/PROJECT_BRIEF.md`, `README.md`, `internal/config/example.go`, and `cmd/root.go` with current package structure, keybindings, and platform support.

## [0.4.0] - 2026-12-02

### Added

- **12 built-in themes and per-pane colors** (`internal/tui/theme.go`, `internal/config/config.go`):
  - Added 8 built-in themes alongside `ember`, `tidepool`, `paper`, and `contrast`: `tokyo-night`, `catppuccin-mocha`, `catppuccin-latte` (light), `gruvbox-dark`, `dracula`, `nord`, `rose-pine`, and `solarized-light` (light).
  - Added `pane_1`..`pane_8` palette tokens to `[themes.<name>]` inheritance and `[layout]` per-pane controls (`pane_color_mode` across `palette`, `by-source`, `by-project`, `uniform`; `pane_colors`; and `[layout.panes.<slot>]` `border`, `title`, and `badge` overrides for `list`, `preview`, `usage_summary`, `usage_models`, and `live_1`..`live_16`).
- **Typography presets and built-in Markdown reader** (`internal/tui/typography.go`, `internal/tui/markdown.go`, `internal/tui/doc_tab.go`):
  - Added `[typography]` configuration (`glyphs`: `unicode`, `nerd`, `ascii`; `borders`: `rounded`, `sharp`, `thick`, `minimal`; `density`: `compact`, `comfortable`; `tab_style`: `pill`, `underline`, `bracket`; `italic`; `markdown`).
  - Added built-in Markdown rendering in transcripts (headings, bold, italic, inline code, blockquotes, lists, and fenced code blocks) and the `M` binding in `1 Sessions` to open referenced `.md` files in a scrollable, searchable Markdown tab (`/`, `n`/`N`).
- **Interactive layout controls, Settings overlay, and OSC 52 yank** (`internal/tui/settings_overlay.go`, `internal/config/save.go`, `internal/tui/sessions.go`, `internal/tui/live.go`, `internal/tui/app.go`):
  - Pressing `,` opens the **Settings** overlay with live preview and `s` to atomically save preferences (`theme`, `[layout]`, `[typography]`, `[status_line]`) to `$XDG_CONFIG_HOME/ccdeck/config.toml` (`0600`).
  - Added `1 Sessions` controls (`P` preview toggle, `{`/`}` split resize, `A` subagent transcript tab, `M` referenced `.md` tab) and `2 Live` controls (`L` layout cycle across `auto`, `grid`, `columns`, `rows`, `main-side`; `m` pin/unpin; `<`/`>` pane swap; `{`/`}` `main-side` split resize).
  - Added `y` anywhere to copy the selected session's resume command (`claude --resume` / `agy --resume`), focused transcript entry, or active Markdown file path via OSC 52 clipboard.
- **Live OS process-tree resource status line** (`internal/tui/statusline_bar.go`, `internal/claude/resources*.go`, `internal/agy/resources*.go`, `internal/core/core.go`):
  - Added read-only OS process-tree sampling (`core.Resources` via Linux `/proc` and macOS `ps`) for CPU %, RSS memory, and process count across live `claude` and `agy` process trees, plus rolling 5-minute token burn rate (`tok/m`) and max context %.
  - Added the `[status_line]` config table (`enabled`, `show_resources`, `show_burn_rate`, `show_self_mem`), `B` live toggle, bottom status bar, and per-pane CPU/RSS indicators in `2 Live`.
- **Non-destructive multi-tab bar and native terminal tab launching** (`internal/tui/app.go`, `internal/launch/launch.go`):
  - Added up to 6 persistent transcript and Markdown tabs (`o` or double-clicking a session/pane, `A` for subagents, `M` for `.md` files; `4`..`9` to jump, `[`/`]` to cycle, `ctrl+w`/`X` or clicking `×` to close, clickable header tabs).
  - Added `[resume] mode = "tab"` and upgraded `"auto"` to launch sessions in a detached `tmux` window or native terminal tab (`wt.exe` + `wsl.exe` on Windows Terminal/WSL, `WezTerm`, `Kitty`, `gnome-terminal`, `konsole`, `xfce4-terminal`) using direct argument vectors without shell interpolation before falling back to `suspend`.
- **CLI and Antigravity CLI (`agy`) parity** (`cmd/show.go`, `cmd/completion.go`, `cmd/doctor.go`, `internal/agy/proc_darwin.go`, `internal/agy/models.go`):
  - Added `ccdeck show <id> --markdown`, explicit `[bash|zsh|fish|powershell]` argument handling in `ccdeck completion`, and `tab launcher` reporting in `ccdeck doctor`.
  - Added macOS (`darwin`) live `agy` process detection via `ps` and a built-in Gemini/Claude context-window prefix catalog in `internal/agy`.

### Changed

- `Launcher.New` (`n` in `1 Sessions`) now falls back to `agy` when `claude` is not installed on `PATH`.

## [0.3.0] - 2026-12-02

### Added

- Live session detection for Antigravity CLI (`agy`) on Linux (`internal/agy/proc_linux.go`): active `agy` sessions appear in `2 Live` and `ccdeck list --live` with `busy` and `idle` transitions derived from `/proc` (UID-checked, non-zombie) and transcript `status`/activity windows.
- Built-in `ccdeck update` subcommand (`cmd/update.go`) supporting `--check` and `--version`, HTTPS-only requests and redirects, SHA-256 verification against `checksums.txt`, bounded regular-file extraction, and atomic self-replacement.
- One-line POSIX `install.sh` installer and updater for Linux and macOS (`--proto '=https' --proto-redir '=https' --tlsv1.2`, strict tag validation, SHA-256 verification, and atomic install).

## [0.2.1] - 2026-12-02

### Documentation

- Updated `README.md` and `docs/ARCHITECTURE.md` to document Antigravity CLI (`agy`) support, `--agy-dir`, `[resume] agy`, `internal/agy`, and `MultiStore`.
- Added project-level `GEMINI.md` rules for Antigravity CLI development.

## [0.2.0] - 2026-12-02

### Added

- Antigravity CLI (`agy`) session support (`internal/agy`, `--agy-dir`, `$ANTIGRAVITY_CLI_DIR`, default `~/.gemini/antigravity-cli`):
  - Read-only discovery and live `fsnotify` watching (with polling fallback) of `brain/<id>/.system_generated/logs/transcript.jsonl` and `.system_generated/subagents/*.json`.
  - Extracts prompts (`<USER_REQUEST>`), models, per-model token usage, `ContextTokens`, tool calls/results, `workspaceUris` project directories, and folds subagents into parent sessions.
  - `MultiStore` (`internal/index/multi.go`) merges Claude Code and Antigravity CLI sessions seamlessly across `ccdeck`, `list`, `show`, prompt search, and daily usage rollups while tolerating either default directory missing.
  - `[resume] agy` config option and `agy --resume <id>` launch support (suspend, `tmux-window`, `tmux-split`).
  - `Source` field on `core.Session`, `agy` diagnostics in `ccdeck doctor`, `source` + `agy` entry labels in `ccdeck show`, and a subtle source indicator in the TUI preview pane.

### Changed

- Hardened and simplified `internal/index`, `internal/claude`, `internal/meter`, `cmd/statusline`, `internal/config`, and `internal/tui` (atomic per-file `syncFile`, unified `Store.reconcile`, pre-open `Lstat` regular-file and bounded-read guards, `livePane` consolidation, and strict `config` `[prices]` validation).

## [0.1.4] - 2026-12-02

### Fixed

- Guarded `internal/meter` JSON number decoding against empty slices.
- Avoided signalling a wrapped `ccdeck statusline` command's process group a second time after `Wait` when cancellation already terminated the group.
- Added regular-file checks and size bounds when reading `history.jsonl` (64 MiB), `cache/model-catalog/*.json` (16 MiB), `.claude.json` price cache (32 MiB), and subagent `.meta.json` files (1 MiB).

## [0.1.3] - 2026-11-19

### Changed

- CI now runs the test suite on macOS as well as Linux.

## [0.1.2] - 2026-11-19

### Fixed

- A subagent whose session directory appeared with the subagent already written in it (the whole
  `<session>/subagents/...` tree created before ccdeck had watched the new directory, as on a busy machine) was
  not shown until the next sweep, up to 30 seconds later. A session directory moved away with its subagents
  likewise left them listed until the sweep. Both now show at once.

## [0.1.1] - 2026-11-19

### Fixed

Found by running against a real Claude Code 2.1.328 session.

- The status line was fitted to `COLUMNS`, but Claude Code draws it with two cells of padding on each side and cuts
  what does not fit, so a line that just fitted lost its end. It is now fitted to `COLUMNS - 4`.
- After a compaction the dashboard showed the context from before it (from the transcript), or 0% (from the
  status-line meter, which Claude Code feeds a used percentage of 0 with no tokens until its next request). The
  context is now unknown, shown as `—`, until the next reply, and the status line leaves it out. `ccdeck show`
  prints an unknown context as `-` instead of `0 (window unknown)`.

### Changed

- The index cache format changed (accumulator state version 4); the first start after upgrading reads every
  transcript again.

## [0.1.0] - 2026-11-19

First version.

### Added

- `ccdeck`, a terminal dashboard for Claude Code sessions. It reads the files Claude Code keeps under
  `~/.claude` (or `--claude-dir`, or `$CLAUDE_CONFIG_DIR`). It never sends prompts and never writes to the
  Claude directory.
- Sessions view: every session in every project with status, title, project, context fill and age; a preview
  with metadata, usage, cost, subagents and the end of the conversation. Fuzzy filter, prompt search over
  `history.jsonl`, sort by recent, project, context or cost, group by project, and scope all, live or ended.
- Live view: a grid of panes, each following one running session. A session waiting for approval gets a pane
  first, with a double border and a `WAITING` badge showing what it waits for. Zoom, focus movement, 1 to 16 panes.
- Usage view: tokens and estimated cost for today and the last seven days, a bar per day, a per-model table, and
  a per-session table with context gauges and last-hour burn-rate sparklines.
- Transcript view: the full conversation with tool calls and thinking folded to one line, search within it, and
  following of new entries.
- Resume, fork and new session through `claude --resume <id>`, `claude --resume <id> --fork-session` and
  `claude`, started in the session's project directory. Modes `suspend`, `tmux-window`, `tmux-split` and `auto`
  (`[resume] mode`). A running session is never resumed twice; inside tmux, `enter` focuses its pane instead.
  `claude` is started with `CLAUDE_CONFIG_DIR` set to the Claude directory ccdeck reads when that is not the
  default `~/.claude`.
- Cost and context figures derived from the transcripts: usage counted once per API response, subagents included;
  cost reported by Claude Code when present, otherwise estimated from `[prices]` in the config file and from
  Claude Code's own price cache and marked with a tilde; a dash when a model has no known price; context
  percentage from Claude Code's model catalog.
- Four built-in themes (`ember`, `tidepool`, `paper`, `contrast`), custom themes with colour token overrides on a
  base that is a built-in or another custom theme (up to five custom themes in a chain; a cycle, an unknown base or
  a chain that is too deep is an error naming the config key), light or dark picked from the terminal background, and `NO_COLOR` support. Status is always
  shown with a glyph and a word as well as a colour.
- Configuration file at `$XDG_CONFIG_HOME/ccdeck/config.toml` (`~/.config/ccdeck/config.toml`): `theme`,
  `[layout]`, `[resume]`, `[keys]`, `[themes.<name>]` and `[prices."<model>"]`. Unknown keys and bad values are
  errors that name the key.
- Commands `ccdeck list [--json] [--live]`, `ccdeck show <id> [--json] [-n N | --entries N]`, `ccdeck doctor`,
  `ccdeck version` (also `-v` and `--version`) and `ccdeck completion <shell>`; flags `--claude-dir`, `--config`,
  `--theme` and `--demo`.
- The version and commit come from the build flags that `make install` and the release archives set, and from the
  build information Go records in the binary otherwise, so a plain `go install` reports its module version, or the
  commit it was built from (marked `-dirty` for uncommitted changes), instead of `dev (none)`.
- `ccdeck doctor` reports the Claude directory, index scan results including skipped lines, live sessions, tmux,
  the `claude` binary, the config file and the colour profile, and prints an example config. It is the first thing
  to run when numbers look wrong.
- `ccdeck --demo` runs the dashboard on invented, moving data and reads nothing from the Claude directory.
- A Claude directory that does not exist or cannot be read is an error naming it, not an empty list.
- A cache of derived numbers (no conversation text) in `$XDG_CACHE_HOME/ccdeck` makes later start-ups fast.
- GoReleaser archives for Linux and macOS (amd64 and arm64) containing the license, README and changelog.
- Opt-in status-line meter. `ccdeck statusline` is a Claude Code status-line command: it records Claude Code's own
  context figure, running cost and the account's rate limits (5-hour, 7-day and spend windows) in
  `$XDG_STATE_HOME/ccdeck/meter/<session id>.json` (numbers only, mode 0600, replaced atomically) and prints a
  status line fitted to `COLUMNS`. `--wrap '<command>'` keeps an existing status line; a wrapped command that
  fails, prints nothing or outlives `--wrap-timeout` is stopped with everything it started and ccdeck's own line is
  printed, and one that succeeds keeps its background jobs and its output, even when a job holds stdout open. The helper always
  exits 0 with a line and takes a few milliseconds. ccdeck never edits Claude Code's settings; `ccdeck doctor`
  reports whether the meter is feeding and prints the setting when it is not.
- With the meter on, a session's context and cost are Claude Code's own when its report is at least as new as the
  latest reply (cost kind `claude`, shown as "Claude Code's estimate"); a cost recorded at the end of the session
  still wins. The top bar shows the tightest rate-limit window with its reset time, and the Usage view lists every
  window; a window at 80% or more is marked with `!`. Rate limits come only from the reports of sessions in the
  Claude directory being read, and each window shows the highest use reported for it (or a later window), not the
  newest report's figure, which an idle session re-reports long after it was current. Without the meter nothing changes. Reports of sessions no
  longer running are deleted after 30 days. `ccdeck show` prints the last report; `list --json` includes it.
- Estimated cost respects the price tiers in Claude Code's price cache. A response served in fast mode
  (`usage.speed` `fast`) is priced at the model's fast rates, and a response whose prompt (input plus cache reads
  and writes) is above the model's `longPrompt.abovePromptTokens` at its long-prompt rates, request by request when
  the response lists its requests. Usage is kept per tier under keys such as `claude-opus-5-5+fast`, shown as
  `opus 5.5 fast` in the Usage view's model table and as `claude-opus-5-5 (fast)` by `ccdeck show`; the session's
  model stays the plain id. A tier with no rates of its own, a response both fast and long, and a speed ccdeck does
  not know have no price, so such a session shows tokens only rather than a figure at the base rate. `[prices]` may
  name `+fast`, `+long` and `+fast+long` keys. `ccdeck doctor` counts the models with tier rates and lists the
  tiers used and whether each is priced. The index cache is rebuilt once, and again whenever a long-prompt
  threshold changes. Not modelled: Claude Code's 10% surcharge on US-only inference.
- `--demo` includes invented meter figures and rate limits.
- Text inputs (filter, prompt search, find) of ccdeck's own, so that every ccdeck process, the status-line helper
  included, starts in a few milliseconds on WSL: the clipboard package behind Bubbles' input searched `PATH`,
  Windows directories included, for clipboard tools at start-up, which took up to half a second. Pasting works
  through the terminal's bracketed paste; `ctrl+v` does not read the system clipboard itself.
