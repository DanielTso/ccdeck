# ccdeck — Project Rules (`GEMINI.md`)

`ccdeck` is a read-only terminal dashboard (Bubble Tea v2, Go) for Claude Code (`~/.claude`) and Antigravity CLI (`~/.gemini/antigravity-cli`) sessions.

## Non-Negotiable Invariants

- **Read-only on agent directories**: Never write to `~/.claude`, `~/.gemini/antigravity-cli`, or any user settings/transcripts. No credential/secret file reads, and no network calls in normal operation (ONLY explicit `ccdeck update` contacts GitHub Releases over HTTPS with SHA-256 verification). The only config write is explicit user-triggered saving (`s` in the `,` Settings overlay via `config.Save`) to `$XDG_CONFIG_HOME/ccdeck/config.toml`.
- **Regular-file & bounded-read discipline**: Always check regular-file status (`Lstat` / `Type().IsRegular()`) before opening untrusted paths (avoid FIFO open hangs and symlink escapes) and bound file/line reads.
- **No shell interpolation**: Commands in `internal/launch` (tmux 3.0+ argv and native terminal tab launchers) must use direct argument vectors (`exec.Command`), never `sh -c`.

## Package Boundaries

Enforced automatically by `arch_test.go` during `go test ./...`:

- `internal/core/`: Frozen shared contract (`Session`, `Entry`, `Store`, `Launcher`). Imports stdlib only.
- `internal/tui/`: Imports `internal/core` only — never `claude`, `agy`, `index`, `procres`, `config`, `launch`, or `meter`. Includes multi-tab session/doc management (`app.go`, `tabs.go`, `doc_tab.go`), Markdown rendering (`markdown.go`), typography presets (`typography.go`), live resource status bar (`statusline_bar.go`), and interactive settings overlay (`settings_overlay.go`).
- `internal/procres/`: Shared read-only OS process-tree resource sampler (Linux `/proc` + macOS `ps`, `500ms` cached snapshot + `250ms` min CPU window). Imports stdlib + `internal/core` only.
- `internal/claude/` and `internal/agy/`: Independent read-only parsers/stores; neither may import the other (both delegate OS resource sampling to `internal/procres`). `internal/agy/` also includes macOS process detection (`proc_darwin.go`) and context-window prefix lookup (`models.go`).
- `internal/index/`: Claude Code store + `MultiStore` (`multi.go`) combining `ReadyStore` implementations.
- `internal/config/`: TOML config loading, validation, example generation, and explicit atomic saving (`save.go`).
- `cmd/`: CLI wiring (`--claude-dir`, `--agy-dir`, `--config`, `--theme`, `--demo`), `list`, `show` (with `--markdown`), `doctor` (with `tab launcher`), `statusline`, `update`, `version`, `completion`.

## Deterministic Verification Gates

Run these before committing any code change:

```bash
gofmt -s -l .
go vet ./...
golangci-lint run ./...
go test -count=1 -race -cover ./...
go build -o ./bin/ccdeck .
GOOS=darwin go build ./...
GOOS=freebsd go build ./...
```

## Git & Release Conventions

- Always use HTTPS for `origin` (`https://github.com/DanielTso/ccdeck.git`), never SSH.
- Update `CHANGELOG.md` before tagging a release (`git tag -a vX.Y.Z -m "Release vX.Y.Z"`). GoReleaser publishes release binaries on tag push.
- **Keep the GitHub Wiki in sync**: During PRs, updates, commits, releases, tags, and pushes that affect user-facing features, CLI flags, config, architecture, or release versions, clone `https://github.com/DanielTso/ccdeck.wiki.git` (HTTPS), update all affected wiki pages, verify internal wiki links, commit, and push to the wiki's `master` branch.
- Do not commit untracked scratch or local handoff files.
