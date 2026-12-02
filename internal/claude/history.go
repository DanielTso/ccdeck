package claude

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/DanielTso/ccdeck/internal/core"
)

const maxHistoryBytes = 64 << 20

// ReadHistory reads history.jsonl (Paths.HistoryFile): one hit per prompt
// the user submitted, in file order (oldest first). Malformed lines and
// lines without text are skipped. A missing file is an error satisfying
// errors.Is(err, fs.ErrNotExist).
func ReadHistory(path string) ([]core.PromptHit, error) {
	return readHistory(path, maxHistoryBytes)
}

func readHistory(path string, maxBytes int64) ([]core.PromptHit, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only: nothing to flush
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("read %s: not a regular file", path)
	}

	var hits []core.PromptHit
	var readBytes int64
	r := bufio.NewReaderSize(io.LimitReader(f, maxBytes+1), 64*1024)
	for {
		line, err := r.ReadBytes('\n')
		readBytes += int64(len(line))
		if readBytes > maxBytes {
			return hits, fmt.Errorf("read %s: larger than %d bytes", path, maxBytes)
		}
		if len(bytes.TrimSpace(line)) > 0 && (err == nil || errors.Is(err, io.EOF)) {
			var h struct {
				Display   string `json:"display"`
				Timestamp int64  `json:"timestamp"`
				SessionID string `json:"sessionId"`
			}
			if decodeTolerant(line, &h) == nil && h.Display != "" {
				hit := core.PromptHit{SessionID: h.SessionID, Text: h.Display}
				if h.Timestamp > 0 {
					hit.Time = millis(h.Timestamp)
				}
				hits = append(hits, hit)
			}
		}
		if errors.Is(err, io.EOF) {
			return hits, nil
		}
		if err != nil {
			return hits, fmt.Errorf("read %s: %w", path, err)
		}
	}
}
