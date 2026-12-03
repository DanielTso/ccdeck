package agy

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DanielTso/ccdeck/internal/core"
)

const (
	recentWindow       = time.Hour
	maxTranscriptBytes = 256 << 20 // 256 MiB cap per transcript read
	maxLineBytes       = 16 << 20  // 16 MiB cap per single JSONL line
)

type fileStamp struct {
	Size  int64
	MTime int64
}

func stampOf(fi os.FileInfo) fileStamp {
	return fileStamp{Size: fi.Size(), MTime: fi.ModTime().UnixNano()}
}

type parsedTranscript struct {
	session    core.Session
	prompts    []core.PromptHit
	days       dayBuckets
	lastStatus string
	lines      int
	skipped    int
	stamp      fileStamp
}

func scanJSONL(path string, fn func(wireLine)) (os.FileInfo, int, int, error) {
	return scanJSONLBounded(path, maxTranscriptBytes, maxLineBytes, fn)
}

func scanJSONLBounded(path string, maxBytes, maxLine int64, fn func(wireLine)) (os.FileInfo, int, int, error) {
	f, info, err := openRegular(path)
	if err != nil {
		return nil, 0, 0, err
	}
	defer func() { _ = f.Close() }() // read-only

	r := bufio.NewReaderSize(io.LimitReader(f, maxBytes+1), 64*1024)
	var lines, skipped int
	var totalBytes int64
	var buf []byte
	for {
		frag, readErr := r.ReadSlice('\n')
		totalBytes += int64(len(frag))
		if totalBytes > maxBytes {
			return nil, lines, skipped, fmt.Errorf("read %s: larger than %d bytes", path, maxBytes)
		}
		oversized := false
		if errors.Is(readErr, bufio.ErrBufferFull) {
			buf = append(buf[:0], frag...)
			if int64(len(buf)) > maxLine {
				oversized = true
				buf = nil
			}
			for errors.Is(readErr, bufio.ErrBufferFull) {
				frag, readErr = r.ReadSlice('\n')
				totalBytes += int64(len(frag))
				if totalBytes > maxBytes {
					return nil, lines, skipped, fmt.Errorf("read %s: larger than %d bytes", path, maxBytes)
				}
				if !oversized {
					if int64(len(buf))+int64(len(frag)) > maxLine {
						oversized = true
						buf = nil
					} else {
						buf = append(buf, frag...)
					}
				}
			}
			frag = buf
		} else if int64(len(frag)) > maxLine {
			oversized = true
		}
		if oversized {
			lines++
			skipped++
		} else if len(bytes.TrimSpace(frag)) > 0 {
			lines++
			if l, ok := decodeLine(frag); ok {
				fn(l)
			} else {
				skipped++
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return info, lines, skipped, nil
			}
			return nil, lines, skipped, readErr
		}
	}
}

func parseTranscript(id, path string) (parsedTranscript, error) {
	var (
		startedAt     time.Time
		lastActivity  time.Time
		firstPrompt   string
		lastPrompt    string
		lastModel     string
		lastStatus    string
		turns         int
		messages      int
		toolCalls     int
		contextTokens int64
		preferredDir  string
		fallbackDir   string
		recent        []core.Sample
		prompts       []core.PromptHit
	)
	usage := map[string]core.Usage{}
	days := dayBuckets{}

	info, lines, skipped, err := scanJSONL(path, func(l wireLine) {
		if l.Status != "" {
			lastStatus = l.Status
		}
		ts := parseTime(l.CreatedAt)
		if !ts.IsZero() {
			if startedAt.IsZero() || ts.Before(startedAt) {
				startedAt = ts
			}
			if ts.After(lastActivity) {
				lastActivity = ts
			}
		}

		switch l.Type {
		case "USER_INPUT":
			prompt := extractPrompt(l.Source, l.Content)
			if prompt == "" {
				return
			}
			turns++
			single := oneLine(prompt, 0)
			if single != "" {
				if firstPrompt == "" {
					firstPrompt = oneLine(prompt, titleMaxRunes)
				}
				lastPrompt = single
			}
			prompts = append(prompts, core.PromptHit{
				SessionID: id,
				Time:      ts,
				Text:      prompt,
			})

		case "PLANNER_RESPONSE":
			messages++
			toolCalls += len(l.ToolCalls)
			if l.Model != "" {
				lastModel = l.Model
			}
			u := core.Usage{
				Input:     l.InputTokens,
				CacheRead: l.CacheReadTokens,
				Output:    l.OutputTokens,
			}
			if u != (core.Usage{}) {
				modelKey := l.Model
				if modelKey == "" {
					modelKey = "unknown"
				}
				usage[modelKey] = usage[modelKey].Add(u)
				at := ts
				if at.IsZero() {
					at = lastActivity
				}
				days.record(at, modelKey, u)
			}
			if ctx := l.InputTokens + l.CacheReadTokens; ctx > 0 {
				contextTokens = ctx
			}
			if !ts.IsZero() {
				recent = append(recent, core.Sample{
					Time:   ts,
					Tokens: u.Fresh(),
				})
			}
			for _, tc := range l.ToolCalls {
				if dir := toolCallPath(tc); dir != "" {
					if fallbackDir == "" {
						fallbackDir = dir
					}
					if preferredDir == "" && !strings.Contains(filepath.ToSlash(dir), "/.gemini/") {
						preferredDir = dir
					}
				}
			}
		}
	})
	if err != nil {
		return parsedTranscript{}, err
	}

	modTime := info.ModTime()
	if startedAt.IsZero() {
		startedAt = modTime
	}
	if lastActivity.IsZero() {
		lastActivity = modTime
	}

	title := firstPrompt
	if title == "" {
		title = id
	}
	projectDir := preferredDir
	if projectDir == "" {
		projectDir = fallbackDir
	}

	cutoff := lastActivity.Add(-recentWindow)
	var filteredRecent []core.Sample
	for _, s := range recent {
		if !s.Time.Before(cutoff) {
			filteredRecent = append(filteredRecent, s)
		}
	}

	sess := core.Session{
		ID:            id,
		Source:        "agy",
		Path:          path,
		ProjectDir:    projectDir,
		Title:         title,
		LastPrompt:    lastPrompt,
		Model:         lastModel,
		StartedAt:     startedAt,
		LastActivity:  lastActivity,
		Turns:         turns,
		Messages:      messages,
		ToolCalls:     toolCalls,
		Usage:         usage,
		ContextTokens: contextTokens,
		ContextWindow: contextWindow(lastModel),
		CostKind:      core.CostNone,
		Recent:        filteredRecent,
	}
	return parsedTranscript{
		session:    sess,
		prompts:    prompts,
		days:       days,
		lastStatus: lastStatus,
		lines:      lines,
		skipped:    skipped,
		stamp:      stampOf(info),
	}, nil
}

func parseEntries(path string, limit int) ([]core.Entry, error) {
	var entries []core.Entry
	appendEntry := func(e core.Entry) {
		entries = append(entries, e)
		if limit > 0 && len(entries) > 2*limit {
			copy(entries, entries[len(entries)-limit:])
			clear(entries[limit:])
			entries = entries[:limit]
		}
	}
	_, _, _, err := scanJSONL(path, func(l wireLine) {
		ts := parseTime(l.CreatedAt)
		switch l.Type {
		case "USER_INPUT":
			prompt := extractPrompt(l.Source, l.Content)
			if prompt != "" {
				appendEntry(core.Entry{
					Kind: core.EntryPrompt,
					Time: ts,
					Text: prompt,
				})
			}
		case "PLANNER_RESPONSE":
			if l.Thinking != "" {
				appendEntry(core.Entry{
					Kind:  core.EntryThinking,
					Time:  ts,
					Text:  l.Thinking,
					Model: l.Model,
				})
			}
			if l.Content != "" {
				appendEntry(core.Entry{
					Kind:  core.EntryText,
					Time:  ts,
					Text:  l.Content,
					Model: l.Model,
				})
			}
			for _, tc := range l.ToolCalls {
				appendEntry(core.Entry{
					Kind:  core.EntryToolUse,
					Time:  ts,
					Tool:  tc.Name,
					Text:  toolArgSummary(tc.Args),
					Model: l.Model,
				})
			}
		case "GENERIC":
			isErr := l.Error != "" || l.Status == "ERROR"
			text := l.Content
			if l.Error != "" {
				if text == "" {
					text = l.Error
				} else {
					text = l.Error + "\n" + text
				}
			}
			appendEntry(core.Entry{
				Kind:    core.EntryToolResult,
				Time:    ts,
				Text:    clipRunes(text, toolResultMaxRunes),
				IsError: isErr,
			})
		}
	})
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(entries) > limit {
		entries = slices.Clone(entries[len(entries)-limit:])
	}
	return entries, nil
}
