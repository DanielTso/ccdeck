# ccdeck — Project Rules (`GEMINI.md`)

`ccdeck` is a read-only terminal dashboard (Bubble Tea v2, Go) for Claude Code (`~/.claude`) and Antigravity CLI (`~/.gemini/antigravity-cli`) sessions.

## Non-Negotiable Invariants

- **Read-only on agent directories**: Never write to `~/.claude`, `~/.gemini/antigravity-cli`, or any user settings/transcripts. No credential/secret file reads, and no network calls in normal operation (ONLY explicit `ccdeck update` contacts GitHub Releases over HTTPS with SHA-256 verification).
- **Regular-file & bounded-read discipline**: Always check regular-file status (`Lstat` / `Type().IsRegular()`) before opening untrusted paths (avoid FIFO open hangs and symlink escapes) and bound file/line reads.
- **No shell interpolation**: Commands in `internal/launch` must use direct argument vectors (`exec.Command` / tmux 3.0+ argv), never `sh -c`.

## Package Boundaries

- `internal/core/`: Frozen shared contract (`Session`, `Entry`, `Store`, `Launcher`). Imports stdlib only.
- `internal/tui/`: Imports `internal/core` only — never `claude`, `agy`, `index`, `config`, `launch`, or `meter`.
- `internal/claude/` and `internal/agy/`: Independent read-only parsers/stores; neither may import the other.
- `internal/index/`: Claude Code store + `MultiStore` (`multi.go`) combining `ReadyStore` implementations.
- `cmd/`: CLI wiring (`--claude-dir`, `--agy-dir`, `--config`, `--theme`, `--demo`), `list`, `show`, `doctor`, `statusline`, `update`, `version`.

## Deterministic Verification Gates

Run these before committing any code change:

```bash
gofmt -s -l .
go vet ./...
golangci-lint run ./...
go test -count=1 -race -cover ./...
go build -o ./bin/ccdeck .
```

## Git & Release Conventions

- Always use HTTPS for `origin` (`https://github.com/DanielTso/ccdeck.git`), never SSH.
- Update `CHANGELOG.md` before tagging a release (`git tag -a vX.Y.Z -m "Release vX.Y.Z"`). GoReleaser publishes release binaries on tag push.
- Do not commit untracked scratch or local handoff files.
