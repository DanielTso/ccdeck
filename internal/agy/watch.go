package agy

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

func isRealDir(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.IsDir()
}

func (s *Store) addWatches() {
	if s.w == nil {
		return
	}
	s.watchDir(s.paths.Dir)
	brain := s.paths.BrainDir()
	if !isRealDir(brain) {
		return
	}
	s.watchDir(brain)

	ents, err := os.ReadDir(brain)
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.Type()&fs.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		s.watchSession(filepath.Join(brain, e.Name()))
	}
}

func (s *Store) watchSession(sessDir string) {
	if !isRealDir(sessDir) {
		return
	}
	s.watchDir(sessDir)
	s.watchSysGen(filepath.Join(sessDir, ".system_generated"))
}

func (s *Store) watchSysGen(sysDir string) {
	if !isRealDir(sysDir) {
		return
	}
	s.watchDir(sysDir)
	s.watchDirIfReal(filepath.Join(sysDir, "logs"))
	s.watchDirIfReal(filepath.Join(sysDir, "subagents"))
}

func (s *Store) watchDirIfReal(dir string) {
	if isRealDir(dir) {
		s.watchDir(dir)
	}
}

func (s *Store) watchDir(dir string) {
	if s.w == nil {
		return
	}
	err := s.w.Add(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fsnotify.ErrClosed) {
		s.log.Warn("agy: watch", "dir", dir, "err", err)
	}
}

func (s *Store) watch() {
	defer s.wg.Done()
	timer := time.NewTimer(s.tn.debounce)
	timer.Stop()
	armed := false
	arm := func() {
		if !armed {
			timer.Reset(s.tn.debounce)
			armed = true
		}
	}

	for {
		select {
		case <-s.done:
			timer.Stop()
			return
		case ev, ok := <-s.w.Events:
			if !ok {
				return
			}
			if s.onEvent(ev) {
				arm()
			}
		case err, ok := <-s.w.Errors:
			if !ok {
				return
			}
			s.log.Warn("agy: watch", "err", err)
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				s.addWatches()
				arm()
			}
		case <-timer.C:
			armed = false
			select {
			case s.kick <- struct{}{}:
			default:
			}
		}
	}
}

func (s *Store) onEvent(ev fsnotify.Event) bool {
	if !ev.Has(fsnotify.Create | fsnotify.Write | fsnotify.Remove | fsnotify.Rename) {
		return false
	}
	name := filepath.Clean(ev.Name)
	brain := s.paths.BrainDir()

	var watchFn func(string)
	if name == brain {
		watchFn = func(string) { s.addWatches() }
	} else {
		rel, err := filepath.Rel(brain, name)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return false
		}
		parts := strings.Split(rel, string(filepath.Separator))
		switch len(parts) {
		case 1:
			watchFn = s.watchSession
		case 2:
			if parts[1] != ".system_generated" {
				return false
			}
			watchFn = s.watchSysGen
		case 3:
			if parts[1] != ".system_generated" || (parts[2] != "logs" && parts[2] != "subagents") {
				return false
			}
			watchFn = s.watchDir
		case 4:
			if parts[1] != ".system_generated" {
				return false
			}
			switch parts[2] {
			case "logs":
				return parts[3] == "transcript.jsonl"
			case "subagents":
				return strings.HasSuffix(parts[3], ".json")
			}
			return false
		default:
			return false
		}
	}

	if ev.Has(fsnotify.Create) {
		if isRealDir(name) {
			watchFn(name)
			return true
		}
		return false
	}
	return ev.Has(fsnotify.Remove | fsnotify.Rename)
}
