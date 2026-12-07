// Package agy reads Antigravity CLI (agy) session transcripts and subagent
// metadata from disk and presents them through core.Store.
package agy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const maxMetaBytes = 1 << 20 // 1 MiB cap for subagent metadata files

// Paths describes the on-disk layout of an Antigravity CLI state directory.
type Paths struct {
	Dir string
}

// ResolvePaths resolves the Antigravity CLI directory: dir if non-empty, else
// $ANTIGRAVITY_CLI_DIR, else ~/.gemini/antigravity-cli.
func ResolvePaths(dir string) (Paths, error) {
	if dir != "" {
		return Paths{Dir: filepath.Clean(dir)}, nil
	}
	if env := os.Getenv("ANTIGRAVITY_CLI_DIR"); env != "" {
		return Paths{Dir: filepath.Clean(env)}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("locate home directory: %w", err)
	}
	return Paths{Dir: filepath.Join(home, ".gemini", "antigravity-cli")}, nil
}

// BrainDir returns the directory holding per-conversation artifacts and logs.
func (p Paths) BrainDir() string {
	return filepath.Join(p.Dir, "brain")
}

// TranscriptPath returns the transcript.jsonl path for conversation id.
func (p Paths) TranscriptPath(id string) string {
	return filepath.Join(p.Dir, "brain", id, ".system_generated", "logs", "transcript.jsonl")
}

// SubagentsDir returns the subagents metadata directory for conversation id.
func (p Paths) SubagentsDir(id string) string {
	return filepath.Join(p.Dir, "brain", id, ".system_generated", "subagents")
}

// TranscriptFile identifies one conversation's transcript on disk.
type TranscriptFile struct {
	SessionID string
	Path      string
}

// Transcripts lists every <brain>/<id>/.system_generated/logs/transcript.jsonl
// that is a regular file. A missing brain directory returns nil, nil.
func (p Paths) Transcripts() ([]TranscriptFile, error) {
	ents, err := os.ReadDir(p.BrainDir())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []TranscriptFile
	for _, e := range ents {
		id := e.Name()
		if id == "" {
			continue
		}
		if e.Type()&fs.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		tp := p.TranscriptPath(id)
		fi, err := os.Lstat(tp)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		out = append(out, TranscriptFile{
			SessionID: id,
			Path:      tp,
		})
	}
	return out, nil
}

// SubagentMeta describes a delegated subagent recorded under a conversation's
// subagents directory.
type SubagentMeta struct {
	ConversationID string
	Type           string
	Role           string
	State          string
	WorkspaceDir   string
}

// ReadSubagentMetas reads every *.json metadata file in dir using a bounded
// regular-file read (<= 1 MiB) and tolerant JSON decoding. A missing directory
// returns nil, nil.
func ReadSubagentMetas(dir string) ([]SubagentMeta, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []SubagentMeta
	for _, e := range ents {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := readFileBounded(filepath.Join(dir, name), maxMetaBytes)
		if err != nil {
			continue
		}
		var raw struct {
			ConversationID     string `json:"conversationId"`
			SubagentDescriptor struct {
				TypeName string `json:"typeName"`
				Role     string `json:"role"`
			} `json:"subagentDescriptor"`
			State         string   `json:"state"`
			WorkspaceURIs []string `json:"workspaceUris"`
		}
		if decodeTolerant(data, &raw) != nil {
			continue
		}
		out = append(out, SubagentMeta{
			ConversationID: raw.ConversationID,
			Type:           raw.SubagentDescriptor.TypeName,
			Role:           raw.SubagentDescriptor.Role,
			State:          raw.State,
			WorkspaceDir:   firstFileURIPath(raw.WorkspaceURIs),
		})
	}
	return out, nil
}

func firstFileURIPath(uris []string) string {
	for _, rawURI := range uris {
		u, err := url.Parse(rawURI)
		if err != nil || u.Scheme != "file" || u.Host != "" || u.Path == "" {
			continue
		}
		if hasControlChar(u.Path) {
			continue
		}
		return filepath.Clean(filepath.FromSlash(u.Path))
	}
	return ""
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func openRegular(path string) (*os.File, os.FileInfo, error) {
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

func readFileBounded(path string, maxBytes int64) ([]byte, error) {
	f, info, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("read %s: larger than %d bytes", path, maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("read %s: larger than %d bytes", path, maxBytes)
	}
	return data, nil
}

var errNotObject = errors.New("not a JSON object")

// decodeTolerant unmarshals a JSON object into v while ignoring type mismatches
// on individual fields so other valid fields are still populated.
func decodeTolerant(data []byte, v any) error {
	if trimmed := bytes.TrimLeft(data, " \t\r\n"); len(trimmed) == 0 || trimmed[0] != '{' {
		return errNotObject
	}
	err := json.Unmarshal(data, v)
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return nil
	}
	return err
}
