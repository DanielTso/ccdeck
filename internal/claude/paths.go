package claude

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Paths is the layout of a Claude directory.
type Paths struct {
	Dir        string // the Claude directory, normally ~/.claude
	ConfigFile string // Claude Code's global config file, normally ~/.claude.json
}

// ResolvePaths finds the Claude directory: dir when not empty, else
// $CLAUDE_CONFIG_DIR, else ~/.claude. The global config file is
// <dir>/.claude.json when the directory was given explicitly (by dir or
// the environment) and that file exists, else ~/.claude.json. Nothing is
// required to exist.
func ResolvePaths(dir string) (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil && dir == "" && os.Getenv("CLAUDE_CONFIG_DIR") == "" {
		return Paths{}, fmt.Errorf("locate home directory: %w", err)
	}
	return resolvePaths(dir, os.Getenv("CLAUDE_CONFIG_DIR"), home), nil
}

func resolvePaths(dir, env, home string) Paths {
	explicit := true
	switch {
	case dir != "":
	case env != "":
		dir = env
	default:
		dir, explicit = filepath.Join(home, ".claude"), false
	}
	p := Paths{Dir: filepath.Clean(dir), ConfigFile: filepath.Join(home, ".claude.json")}
	if explicit {
		inside := filepath.Join(p.Dir, ".claude.json")
		if _, err := os.Stat(inside); err == nil || home == "" {
			p.ConfigFile = inside
		}
	}
	return p
}

// ProjectsDir holds one directory per project, each with the transcripts
// of its sessions.
func (p Paths) ProjectsDir() string { return filepath.Join(p.Dir, "projects") }

// SessionsDir holds the live session registry.
func (p Paths) SessionsDir() string { return filepath.Join(p.Dir, "sessions") }

// HistoryFile is the prompt history.
func (p Paths) HistoryFile() string { return filepath.Join(p.Dir, "history.jsonl") }

// CatalogDir holds the model catalog.
func (p Paths) CatalogDir() string { return filepath.Join(p.Dir, "cache", "model-catalog") }

// TranscriptFile is the main transcript of one session.
type TranscriptFile struct {
	SessionID string
	Path      string
}

// SessionRegistrationFile returns the live registry file path for pid.
func (p Paths) SessionRegistrationFile(pid int) string {
	return filepath.Join(p.SessionsDir(), strconv.Itoa(pid)+".json")
}

// TranscriptsInDir lists the main session transcripts directly inside one
// project directory.
func (p Paths) TranscriptsInDir(dir string) ([]TranscriptFile, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []TranscriptFile
	for _, e := range ents {
		name := e.Name()
		if e.Type().IsRegular() && strings.HasSuffix(name, ".jsonl") && len(name) > len(".jsonl") {
			out = append(out, TranscriptFile{
				SessionID: strings.TrimSuffix(name, ".jsonl"),
				Path:      filepath.Join(dir, name),
			})
		}
	}
	return out, nil
}

// Transcripts lists every session transcript, projects/<slug>/<id>.jsonl.
// A missing projects directory means no transcripts.
func (p Paths) Transcripts() ([]TranscriptFile, error) {
	projects, err := os.ReadDir(p.ProjectsDir())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []TranscriptFile
	for _, proj := range projects {
		if !proj.IsDir() {
			continue
		}
		ts, err := p.TranscriptsInDir(filepath.Join(p.ProjectsDir(), proj.Name()))
		if err != nil {
			continue // vanished or unreadable: skip the project
		}
		out = append(out, ts...)
	}
	return out, nil
}

// TranscriptFor maps a path under ProjectsDir to its session ID and main
// transcript path.
func (p Paths) TranscriptFor(path string) (TranscriptFile, bool) {
	rel, err := filepath.Rel(p.ProjectsDir(), path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return TranscriptFile{}, false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	var id string
	switch {
	case len(parts) == 2 && strings.HasSuffix(parts[1], ".jsonl"):
		id = strings.TrimSuffix(parts[1], ".jsonl")
	case len(parts) == 2 && filepath.Ext(parts[1]) == "":
		id = parts[1] // a session id has no extension; a file name usually does
	case len(parts) > 2:
		id = parts[1]
	}
	if id == "" {
		return TranscriptFile{}, false
	}
	return TranscriptFile{
		SessionID: id,
		Path:      filepath.Join(p.ProjectsDir(), parts[0], id+".jsonl"),
	}, true
}

// SessionOf maps a path under ProjectsDir to the session it belongs to: a
// transcript projects/<slug>/<id>.jsonl, the session's directory
// projects/<slug>/<id>, or anything under it such as a subagent transcript.
// The directory counts because it can appear with its subagents already in
// it, or be moved away with them, and then it is the only path that tells.
// ok is false for any other path, such as a file in the project directory
// that is not a transcript.
func (p Paths) SessionOf(path string) (id string, ok bool) {
	tf, ok := p.TranscriptFor(path)
	return tf.SessionID, ok
}

// SubagentFile is one subagent transcript of a session.
type SubagentFile struct {
	ID       string // agent id
	Path     string // agent-<id>.jsonl
	MetaPath string // agent-<id>.meta.json beside it; may not exist
}

// SubagentsDir is where a session's subagent transcripts live, given the
// session's transcript path.
func SubagentsDir(transcript string) string {
	return filepath.Join(strings.TrimSuffix(transcript, ".jsonl"), "subagents")
}

// SubagentFiles lists the subagent transcripts of the session whose main
// transcript is at transcript. They are found anywhere under SubagentsDir,
// including nested directories such as workflows/<run>/. A session with no
// subagents yields none.
func SubagentFiles(transcript string) ([]SubagentFile, error) {
	root := SubagentsDir(transcript)
	var out []SubagentFile
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root && errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipDir
			}
			if d != nil && d.IsDir() && path != root {
				return filepath.SkipDir // unreadable subdirectory
			}
			return err
		}
		name := d.Name()
		if !d.Type().IsRegular() || !strings.HasPrefix(name, "agent-") || !strings.HasSuffix(name, ".jsonl") {
			return nil
		}
		base := strings.TrimSuffix(path, ".jsonl")
		id := strings.TrimPrefix(strings.TrimSuffix(name, ".jsonl"), "agent-")
		if id != "" {
			out = append(out, SubagentFile{ID: id, Path: path, MetaPath: base + ".meta.json"})
		}
		return nil
	})
	return out, err
}

// SubagentMeta describes a subagent, from its .meta.json file.
type SubagentMeta struct {
	AgentType   string `json:"agentType"`
	Description string `json:"description"`
	Model       string `json:"model"` // as requested, often an alias such as "sonnet"
	ToolUseID   string `json:"toolUseId"`
}

const maxMetaBytes = 1 << 20

// ReadSubagentMeta reads a subagent's .meta.json file.
func ReadSubagentMeta(path string) (SubagentMeta, error) {
	data, err := readFileBounded(path, maxMetaBytes)
	if err != nil {
		return SubagentMeta{}, err
	}
	var m SubagentMeta
	if err := decodeTolerant(data, &m); err != nil {
		return SubagentMeta{}, fmt.Errorf("decode %s: %w", path, err)
	}
	return m, nil
}

// OpenRegular opens path for reading after verifying via Lstat and Stat that
// it is a regular file (rejecting symlinks, FIFOs, devices, and directories)
// and that the opened descriptor refers to the same file.
func OpenRegular(path string) (*os.File, os.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("read %s: not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(linfo, info) {
		_ = f.Close()
		return nil, nil, fmt.Errorf("read %s: not a regular file", path)
	}
	return f, info, nil
}

func openRegularBounded(path string, maxBytes int64) (*os.File, error) {
	f, info, err := OpenRegular(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxBytes {
		_ = f.Close()
		return nil, fmt.Errorf("read %s: larger than %d bytes", path, maxBytes)
	}
	return f, nil
}

// ReadFileBounded reads a regular file up to maxBytes, returning an error if
// it is not a regular file or exceeds maxBytes.
func ReadFileBounded(path string, maxBytes int64) ([]byte, error) {
	f, err := openRegularBounded(path, maxBytes)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("read %s: larger than %d bytes", path, maxBytes)
	}
	return data, nil
}

func readFileBounded(path string, maxBytes int64) ([]byte, error) {
	return ReadFileBounded(path, maxBytes)
}
