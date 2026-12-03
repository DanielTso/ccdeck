package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

type saveLayout struct {
	PreviewRatio   float64               `toml:"preview_ratio"`
	ShowPreview    bool                  `toml:"show_preview"`
	LivePanes      int                   `toml:"live_panes"`
	LiveLayout     string                `toml:"live_layout"`
	GroupByProject bool                  `toml:"group_by_project"`
	PaneColorMode  string                `toml:"pane_color_mode"`
	PaneColors     []string              `toml:"pane_colors,omitempty"`
	Panes          map[string]PaneColors `toml:"panes,omitempty"`
}

type saveFile struct {
	Theme      string                    `toml:"theme,omitempty"`
	Layout     saveLayout                `toml:"layout"`
	Typography Typography                `toml:"typography"`
	StatusLine StatusLine                `toml:"status_line"`
	Resume     Resume                    `toml:"resume"`
	Keys       map[string][]string       `toml:"keys,omitempty"`
	Themes     map[string]map[string]any `toml:"themes,omitempty"`
	Prices     map[string]Price          `toml:"prices,omitempty"`
}

// Save validates cfg and writes it atomically as TOML to path, or to
// DefaultPath when path is empty.
func Save(path string, cfg Config) error {
	if path == "" {
		p, err := DefaultPath()
		if err != nil {
			return err
		}
		path = p
	}
	if err := validate(cfg); err != nil {
		return fmt.Errorf("config: %s: %w", path, err)
	}

	raw := toSaveFile(cfg)
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(raw); err != nil {
		return fmt.Errorf("config: %s: %w", path, err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("config: %w", err)
	}

	f, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()

	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("config: %w", err)
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return fmt.Errorf("config: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	cleanup = false
	return nil
}

func toSaveFile(cfg Config) saveFile {
	var rawThemes map[string]map[string]any
	if len(cfg.Themes) > 0 {
		rawThemes = make(map[string]map[string]any, len(cfg.Themes))
		for name, t := range cfg.Themes {
			m := make(map[string]any, len(t.Colors)+1)
			for k, v := range t.Colors {
				if k == "base" {
					continue
				}
				m[k] = v
			}
			if t.Base != "" {
				m["base"] = t.Base
			}
			rawThemes[name] = m
		}
	}

	return saveFile{
		Theme: cfg.Theme,
		Layout: saveLayout{
			PreviewRatio:   cfg.Layout.PreviewRatio,
			ShowPreview:    cfg.Layout.ShowPreview,
			LivePanes:      cfg.Layout.LivePanes,
			LiveLayout:     cfg.Layout.LiveLayout,
			GroupByProject: cfg.Layout.GroupByProject,
			PaneColorMode:  cfg.Layout.PaneColorMode,
			PaneColors:     cfg.Layout.PaneColors,
			Panes:          cfg.Layout.Panes,
		},
		Typography: cfg.Typography,
		StatusLine: cfg.StatusLine,
		Resume:     cfg.Resume,
		Keys:       cfg.Keys,
		Themes:     rawThemes,
		Prices:     cfg.Prices,
	}
}
