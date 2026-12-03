package cmd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/DanielTso/ccdeck/internal/agy"
	"github.com/DanielTso/ccdeck/internal/claude"
	"github.com/DanielTso/ccdeck/internal/config"
	"github.com/DanielTso/ccdeck/internal/core"
	"github.com/DanielTso/ccdeck/internal/demo"
	"github.com/DanielTso/ccdeck/internal/index"
	"github.com/DanielTso/ccdeck/internal/launch"
	"github.com/DanielTso/ccdeck/internal/meter"
	"github.com/DanielTso/ccdeck/internal/tui"
)

// settings are the persistent flags every command shares.
type settings struct {
	claudeDir  string
	agyDir     string
	configPath string
	theme      string
	demo       bool
}

func settingsOf(cmd *cobra.Command) settings {
	f := cmd.Flags()
	var s settings
	s.claudeDir, _ = f.GetString("claude-dir")
	s.agyDir, _ = f.GetString("agy-dir")
	s.configPath, _ = f.GetString("config")
	s.theme, _ = f.GetString("theme")
	s.demo, _ = f.GetBool("demo")
	return s
}

// loadedConfig is a config and the file it came from.
type loadedConfig struct {
	config.Config
	path  string // the file read, or that would have been read
	found bool   // the file exists
}

// loadConfig reads the config file. A file named with --config must exist;
// the default file may be missing, which means defaults.
func loadConfig(s settings) (loadedConfig, error) {
	path := s.configPath
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return loadedConfig{}, err
		}
		path = p
	}
	_, err := os.Stat(path)
	found := err == nil
	if s.configPath != "" && !found {
		return loadedConfig{}, fmt.Errorf("config: %w", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		return loadedConfig{}, err
	}
	return loadedConfig{Config: cfg, path: path, found: found}, nil
}

// store is a core.Store that can say when its first scan is complete.
type store interface {
	core.Store
	Ready() <-chan struct{}
}

// demoStore is the demo store, which is complete from the start.
type demoStore struct{ *demo.Store }

var closedChan = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

func (demoStore) Ready() <-chan struct{} { return closedChan }

// openStore opens the demo store, or the index over the Claude and
// Antigravity CLI directories. animate makes the demo store move; the commands
// that print once leave it still.
func openStore(s settings, cfg config.Config, log *slog.Logger, animate bool) (store, error) {
	if s.demo {
		var every time.Duration
		if animate {
			every = time.Second
		}
		return demoStore{demo.New(demo.Options{Seed: 1, Interval: every})}, nil
	}
	claudeStore, claudeErr := index.New(index.Options{
		ClaudeDir: s.claudeDir,
		Prices:    indexPrices(cfg.Prices),
		MeterDir:  meterDir(),
		Logger:    log,
	})
	agyStore, agyErr := agy.New(agy.Options{
		AgyDir: s.agyDir,
		Prices: agyPrices(cfg.Prices),
		Logger: log,
	})

	if s.claudeDir != "" && claudeErr != nil {
		if agyStore != nil {
			_ = agyStore.Close()
		}
		if errors.Is(claudeErr, index.ErrClaudeDir) {
			claudeErr = fmt.Errorf("%w\n(choose the directory with --claude-dir or CLAUDE_CONFIG_DIR; ccdeck doctor shows what it finds)", claudeErr)
		}
		return nil, claudeErr
	}
	if s.agyDir != "" && agyErr != nil {
		if claudeStore != nil {
			_ = claudeStore.Close()
		}
		if errors.Is(agyErr, agy.ErrAgyDir) {
			agyErr = fmt.Errorf("%w\n(choose the directory with --agy-dir or ANTIGRAVITY_CLI_DIR; ccdeck doctor shows what it finds)", agyErr)
		}
		return nil, agyErr
	}
	if claudeStore == nil && agyStore == nil {
		return nil, fmt.Errorf("%w; %w\n(choose directories with --claude-dir or CLAUDE_CONFIG_DIR, or --agy-dir or ANTIGRAVITY_CLI_DIR; ccdeck doctor shows what it finds)", claudeErr, agyErr)
	}
	if agyStore == nil {
		return claudeStore, nil
	}
	if claudeStore == nil {
		return agyStore, nil
	}
	return index.NewMulti(claudeStore, agyStore), nil
}

// meterDir is the status-line meter's state directory, or empty, which
// turns the meter off, when there is no home directory to put it in.
func meterDir() string {
	dir, err := meter.Dir()
	if err != nil {
		return ""
	}
	return dir
}

// waitReady waits for the first scan, or for ctx to end.
func waitReady(ctx context.Context, st store) error {
	select {
	case <-st.Ready():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func indexPrices(in map[string]config.Price) map[string]index.Price {
	out := make(map[string]index.Price, len(in))
	for model, p := range in {
		out[model] = index.Price{
			Input:        p.Input,
			Output:       p.Output,
			CacheRead:    p.CacheRead,
			CacheWrite5m: p.CacheWrite5m,
			CacheWrite1h: p.CacheWrite1h,
		}
	}
	return out
}

func agyPrices(in map[string]config.Price) map[string]agy.Price {
	out := make(map[string]agy.Price, len(in))
	for model, p := range in {
		out[model] = agy.Price{
			Input:        p.Input,
			Output:       p.Output,
			CacheRead:    p.CacheRead,
			CacheWrite5m: p.CacheWrite5m,
			CacheWrite1h: p.CacheWrite1h,
		}
	}
	return out
}

func newLauncher(cfg config.Config, s settings) *launch.Launcher {
	return launch.New(launch.Options{
		Mode:      launch.Mode(cfg.Resume.Mode),
		Claude:    cfg.Resume.Claude,
		Agy:       cfg.Resume.Agy,
		ClaudeDir: launchClaudeDir(s, os.Getenv("CLAUDE_CONFIG_DIR")),
		AgyDir:    launchAgyDir(s, os.Getenv("ANTIGRAVITY_CLI_DIR")),
	})
}

// launchClaudeDir is the Claude directory to hand to claude as
// CLAUDE_CONFIG_DIR, so a resumed or new session uses the directory ccdeck
// is showing. It is empty, meaning leave the environment alone, for the
// demo and when the directory is the default ~/.claude with the variable
// unset. The result is absolute, because claude runs in another directory.
func launchClaudeDir(s settings, env string) string {
	return launchDir(s.demo, s.claudeDir, env, func(d string) (string, error) {
		p, err := claude.ResolvePaths(d)
		return p.Dir, err
	}, ".claude")
}

// launchAgyDir is the Antigravity CLI directory to hand to agy as
// ANTIGRAVITY_CLI_DIR, mirroring launchClaudeDir.
func launchAgyDir(s settings, env string) string {
	return launchDir(s.demo, s.agyDir, env, func(d string) (string, error) {
		p, err := agy.ResolvePaths(d)
		return p.Dir, err
	}, ".gemini", "antigravity-cli")
}

func launchDir(demo bool, flagDir, env string, resolve func(string) (string, error), defaultParts ...string) string {
	if demo || (flagDir == "" && env == "") {
		return ""
	}
	dir, err := resolve(flagDir)
	if err != nil {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if env == "" {
		if home, err := os.UserHomeDir(); err == nil && dir == filepath.Join(append([]string{home}, defaultParts...)...) {
			return ""
		}
	}
	return dir
}

// tuiOptions translates the config into the UI's options. theme, when not
// empty, overrides the config's theme.
func tuiOptions(cfg config.Config, theme string, st core.Store, l core.Launcher) tui.Options {
	themes := make(map[string]tui.ThemeSpec, len(cfg.Themes))
	for name, t := range cfg.Themes {
		themes[name] = tui.ThemeSpec{Base: t.Base, Colors: t.Colors}
	}
	if theme == "" {
		theme = cfg.Theme
	}
	o := tui.Options{
		Store:    st,
		Launcher: l,
		Theme:    theme,
		Themes:   themes,
		Layout: tui.Layout{
			PreviewRatio:   cfg.Layout.PreviewRatio,
			LivePanes:      cfg.Layout.LivePanes,
			GroupByProject: cfg.Layout.GroupByProject,
		},
		Keys: cfg.Keys,
	}
	if r, ok := st.(interface{ Ready() <-chan struct{} }); ok {
		o.Ready = r.Ready()
	}
	return o
}
