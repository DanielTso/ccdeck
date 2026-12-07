package agy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/DanielTso/ccdeck/internal/core"
)

func writeTranscript(t *testing.T, baseDir, id string, lines ...string) string {
	t.Helper()
	p := Paths{Dir: baseDir}.TranscriptPath(id)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	content := strings.Join(lines, "\n")
	if content != "" {
		content += "\n"
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func appendTranscript(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for _, l := range lines {
		if _, err := fmt.Fprintln(f, l); err != nil {
			t.Fatal(err)
		}
	}
}

func writeSubagentMeta(t *testing.T, baseDir, parentID, filename string, payload any) string {
	t.Helper()
	dir := Paths{Dir: baseDir}.SubagentsDir(parentID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, filename)
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func waitReady(t *testing.T, s *Store) {
	t.Helper()
	select {
	case <-s.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for store Ready()")
	}
}

func TestResolvePathsAndLayout(t *testing.T) {
	p, err := ResolvePaths("/tmp/custom-agy/../custom-agy")
	if err != nil {
		t.Fatalf("ResolvePaths explicit: %v", err)
	}
	if p.Dir != "/tmp/custom-agy" {
		t.Fatalf("Dir = %q, want /tmp/custom-agy", p.Dir)
	}
	if got := p.BrainDir(); got != "/tmp/custom-agy/brain" {
		t.Errorf("BrainDir = %q", got)
	}
	if got := p.TranscriptPath("s1"); got != "/tmp/custom-agy/brain/s1/.system_generated/logs/transcript.jsonl" {
		t.Errorf("TranscriptPath = %q", got)
	}
	if got := p.SubagentsDir("s1"); got != "/tmp/custom-agy/brain/s1/.system_generated/subagents" {
		t.Errorf("SubagentsDir = %q", got)
	}

	t.Setenv("ANTIGRAVITY_CLI_DIR", "/tmp/env-agy")
	p, err = ResolvePaths("")
	if err != nil || p.Dir != "/tmp/env-agy" {
		t.Fatalf("ResolvePaths env = %+v, err=%v", p, err)
	}

	t.Setenv("ANTIGRAVITY_CLI_DIR", "")
	t.Setenv("HOME", "/tmp/home-agy")
	p, err = ResolvePaths("")
	if err != nil || p.Dir != "/tmp/home-agy/.gemini/antigravity-cli" {
		t.Fatalf("ResolvePaths default = %+v, err=%v", p, err)
	}
}

func TestTranscriptsAndReadSubagentMetas(t *testing.T) {
	dir := t.TempDir()
	p := Paths{Dir: dir}

	// Missing brain/ returns nil, nil.
	tfs, err := p.Transcripts()
	if err != nil || tfs != nil {
		t.Fatalf("missing brain: got %+v, %v", tfs, err)
	}

	// Valid transcript + non-regular transcript dir + plain file in brain/.
	writeTranscript(t, dir, "conv-a", "{}")
	if err := os.WriteFile(filepath.Join(p.BrainDir(), "stray.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.TranscriptPath("conv-dir"), 0o755); err != nil {
		t.Fatal(err)
	}

	tfs, err = p.Transcripts()
	if err != nil {
		t.Fatalf("Transcripts: %v", err)
	}
	if len(tfs) != 1 || tfs[0].SessionID != "conv-a" {
		t.Fatalf("Transcripts = %+v, want [conv-a]", tfs)
	}

	// Missing subagents dir returns nil, nil.
	metas, err := ReadSubagentMetas(p.SubagentsDir("conv-a"))
	if err != nil || metas != nil {
		t.Fatalf("missing subagents: got %+v, %v", metas, err)
	}

	writeSubagentMeta(t, dir, "conv-a", "sub1.json", map[string]any{
		"conversationId": "child-1",
		"subagentDescriptor": map[string]any{
			"typeName": "research",
			"role":     "Agy Schema Researcher",
		},
		"state":          "SUBAGENT_STATE_ALIVE",
		"spawnStepIndex": 12,
		"workspaceUris":  []string{"https://example.com/ignored", "file:///home/denny/cli_projects/cli_ui"},
	})
	// Tolerant JSON with mismatched type on unrelated field.
	writeSubagentMeta(t, dir, "conv-a", "sub2.json", map[string]any{
		"conversationId": "child-2",
		"subagentDescriptor": map[string]any{
			"typeName": "self",
			"role":     "Builder",
		},
		"spawnStepIndex": "not-an-int",
		"workspaceUris":  []string{"file:///tmp/my%20repo"},
	})
	// Malformed JSON and oversized (>1 MiB) should be skipped without failing.
	subDir := p.SubagentsDir("conv-a")
	if err := os.WriteFile(filepath.Join(subDir, "bad.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "huge.json"), make([]byte, maxMetaBytes+10), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "ignore.txt"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	metas, err = ReadSubagentMetas(subDir)
	if err != nil {
		t.Fatalf("ReadSubagentMetas: %v", err)
	}
	if len(metas) != 2 {
		t.Fatalf("len(metas) = %d, want 2: %+v", len(metas), metas)
	}
	if metas[0].ConversationID != "child-1" || metas[0].Type != "research" ||
		metas[0].Role != "Agy Schema Researcher" || metas[0].State != "SUBAGENT_STATE_ALIVE" ||
		metas[0].WorkspaceDir != "/home/denny/cli_projects/cli_ui" {
		t.Errorf("metas[0] = %+v", metas[0])
	}
	if metas[1].ConversationID != "child-2" || metas[1].WorkspaceDir != "/tmp/my repo" {
		t.Errorf("metas[1] = %+v", metas[1])
	}
}

func TestNewErrors(t *testing.T) {
	_, err := New(Options{AgyDir: filepath.Join(t.TempDir(), "does-not-exist")})
	if !errors.Is(err, ErrAgyDir) {
		t.Fatalf("missing dir err = %v, want ErrAgyDir", err)
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = New(Options{AgyDir: file})
	if !errors.Is(err, ErrAgyDir) {
		t.Fatalf("non-dir err = %v, want ErrAgyDir", err)
	}
}

func TestStoreParsingPromptsEntriesAndCost(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	tOld := now.Add(-2 * time.Hour)
	t1 := now.Add(-40 * time.Minute)
	t2 := now.Add(-30 * time.Minute)
	t3 := now.Add(-10 * time.Minute)

	// Include a >100 KiB line to prove bufio.Reader handles lines larger than bufio.Scanner's 64 KiB cap.
	bigThinking := strings.Repeat("a", 100*1024)
	longPrompt := strings.Repeat("x", 150)

	writeTranscript(t, dir, "sess-1",
		"not valid json",
		mustJSON(t, map[string]any{
			"step_index": 0,
			"source":     "SYSTEM",
			"type":       "SYSTEM_MESSAGE",
			"created_at": tOld.Format(time.RFC3339Nano),
			"content":    "system init",
		}),
		// USER_EXPLICIT with <CONTEXT_SUMMARY>-only line should be ignored; real prompt on USER_REQUEST.
		mustJSON(t, map[string]any{
			"step_index": 1,
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": t1.Format(time.RFC3339),
			"content":    "<CONTEXT_SUMMARY>summary only</CONTEXT_SUMMARY>",
		}),
		mustJSON(t, map[string]any{
			"step_index": 2,
			"source":     "SYSTEM_SDK",
			"type":       "USER_INPUT",
			"created_at": t1.Format(time.RFC3339),
			"content":    "prefix\n<USER_REQUEST>\n  " + longPrompt + "\n\tsecond   line \n</USER_REQUEST>\nsuffix",
		}),
		mustJSON(t, map[string]any{
			"step_index":        3,
			"source":            "MODEL",
			"type":              "PLANNER_RESPONSE",
			"status":            "DONE",
			"created_at":        tOld.Format(time.RFC3339Nano),
			"model":             "gemini-2.5-pro",
			"input_tokens":      1000,
			"cache_read_tokens": 500,
			"output_tokens":     200,
			"thinking":          bigThinking,
			"content":           "reading file now",
			"tool_calls": []map[string]any{
				{"name": "read_file", "args": map[string]any{"Path": "/work/proj/main.go"}},
				{"name": "run_command", "args": map[string]any{"CommandLine": "go test ./..."}},
			},
		}),
		mustJSON(t, map[string]any{
			"step_index": 4,
			"source":     "SYSTEM",
			"type":       "GENERIC",
			"status":     "ERROR",
			"created_at": t2.Format(time.RFC3339Nano),
			"content":    "partial output",
			"error":      "command failed",
		}),
		mustJSON(t, map[string]any{
			"step_index": 5,
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": t2.Add(time.Minute).Format(time.RFC3339Nano),
			"content":    "<CONTEXT_SUMMARY>ctx</CONTEXT_SUMMARY>\n  latest\n  prompt   here ",
		}),
		mustJSON(t, map[string]any{
			"step_index":        6,
			"source":            "MODEL",
			"type":              "PLANNER_RESPONSE",
			"status":            "DONE",
			"created_at":        t3.Format(time.RFC3339Nano),
			"model":             "gemini-2.5-flash",
			"input_tokens":      2000,
			"cache_read_tokens": 1000,
			"output_tokens":     400,
			"content":           "all done",
			"tool_calls": []map[string]any{
				{"name": "search_web", "args": map[string]any{"query": "golang bufio reader"}},
			},
		}),
	)

	// Second session with no timestamps and no prompt (falls back to ModTime and ID).
	p2 := writeTranscript(t, dir, "sess-2",
		mustJSON(t, map[string]any{
			"source":            "MODEL",
			"type":              "PLANNER_RESPONSE",
			"model":             "gemini-2.5-pro",
			"input_tokens":      100,
			"output_tokens":     50,
			"cache_read_tokens": 25,
		}),
	)
	mod2 := now.Add(-5 * time.Minute)
	if err := os.Chtimes(p2, mod2, mod2); err != nil {
		t.Fatal(err)
	}

	prices := map[string]Price{
		"gemini-2.5-pro":   {Input: 2.0, Output: 10.0, CacheRead: 0.5},
		"gemini-2.5-flash": {Input: 0.5, Output: 2.0, CacheRead: 0.1},
	}
	s, err := New(Options{AgyDir: dir, Prices: prices})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Close() }()
	waitReady(t, s)

	st := s.Stats()
	if st.Sessions != 2 || st.Files != 2 || st.Skipped != 1 || st.Lines != 9 || !st.Watching || st.Watches == 0 {
		t.Fatalf("Stats = %+v", st)
	}
	if limits, at := s.Limits(); limits != nil || !at.IsZero() {
		t.Fatalf("Limits = %+v, %v", limits, at)
	}

	sessions := s.Sessions()
	if len(sessions) != 2 {
		t.Fatalf("len(Sessions) = %d, want 2", len(sessions))
	}
	// sess-2 has mod2 (now-5m) vs sess-1 t3 (now-10m), so sess-2 comes first.
	if sessions[0].ID != "sess-2" || sessions[1].ID != "sess-1" {
		t.Fatalf("order = [%s, %s], want [sess-2, sess-1]", sessions[0].ID, sessions[1].ID)
	}

	s2 := sessions[0]
	if s2.Source != "agy" || s2.Title != "sess-2" || !s2.StartedAt.Equal(mod2) || !s2.LastActivity.Equal(mod2) {
		t.Errorf("s2 = %+v", s2)
	}

	s1 := sessions[1]
	if s1.Source != "agy" {
		t.Errorf("s1.Source = %q", s1.Source)
	}
	if s1.ProjectDir != "/work/proj" {
		t.Errorf("s1.ProjectDir = %q, want /work/proj", s1.ProjectDir)
	}
	if len([]rune(s1.Title)) != titleMaxRunes || !strings.HasSuffix(s1.Title, "…") {
		t.Errorf("s1.Title rune len = %d, title = %q", len([]rune(s1.Title)), s1.Title)
	}
	if s1.LastPrompt != "latest prompt here" {
		t.Errorf("s1.LastPrompt = %q", s1.LastPrompt)
	}
	if s1.Model != "gemini-2.5-flash" {
		t.Errorf("s1.Model = %q", s1.Model)
	}
	if s1.Turns != 2 || s1.Messages != 2 || s1.ToolCalls != 3 {
		t.Errorf("counts = turns:%d msgs:%d tools:%d", s1.Turns, s1.Messages, s1.ToolCalls)
	}
	if s1.ContextTokens != 3000 {
		t.Errorf("s1.ContextTokens = %d, want 3000", s1.ContextTokens)
	}
	// Only t3 sample is within 1h of LastActivity (tOld was 2h ago).
	if len(s1.Recent) != 1 || s1.Recent[0].Tokens != 2400 {
		t.Errorf("s1.Recent = %+v", s1.Recent)
	}
	if s1.Live != nil {
		t.Errorf("s1.Live = %+v, want nil", s1.Live)
	}
	if s1.CostKind != core.CostEstimated {
		t.Errorf("s1.CostKind = %q, want estimated", s1.CostKind)
	}
	wantCost := (1000*2.0+500*0.5+200*10.0)/1e6 + (2000*0.5+1000*0.1+400*2.0)/1e6
	if diff := s1.CostUSD - wantCost; diff < -1e-12 || diff > 1e-12 {
		t.Errorf("s1.CostUSD = %v, want %v", s1.CostUSD, wantCost)
	}

	// Mutating snapshot must not affect store state.
	s1.Usage["tampered"] = core.Usage{Input: 999}
	s1.Recent[0].Tokens = 999
	fresh, ok := s.Session("sess-1")
	if !ok {
		t.Fatal("Session(sess-1) missing")
	}
	if _, exists := fresh.Usage["tampered"]; exists || fresh.Recent[0].Tokens != 2400 {
		t.Fatalf("store mutated through snapshot: %+v", fresh)
	}

	// Entries checks.
	if _, err := s.Entries("missing", 0); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("Entries(missing) err = %v, want ErrUnknownSession", err)
	}
	entries, err := s.Entries("sess-1", 0)
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	// Expected: Prompt1, Thinking, Text, ToolUse(read_file), ToolUse(run_command), ToolResult(err), Prompt2, Text, ToolUse(search_web) => 9 entries.
	if len(entries) != 9 {
		t.Fatalf("len(entries) = %d, want 9: %+v", len(entries), entries)
	}
	if entries[0].Kind != core.EntryPrompt || entries[1].Kind != core.EntryThinking ||
		len(entries[1].Text) != 100*1024 || entries[3].Tool != "read_file" ||
		entries[3].Text != "/work/proj/main.go" || entries[4].Text != "go test ./..." ||
		!entries[5].IsError || entries[8].Text != "golang bufio reader" {
		t.Errorf("unexpected entries: %+v", entries)
	}
	limited, err := s.Entries("sess-1", 2)
	if err != nil || len(limited) != 2 || limited[0].Kind != core.EntryText || limited[1].Kind != core.EntryToolUse {
		t.Fatalf("Entries(limit=2) = %+v, err=%v", limited, err)
	}

	// SearchPrompts checks.
	hits := s.SearchPrompts("PROMPT", 0)
	if len(hits) != 1 || hits[0].SessionID != "sess-1" || !strings.Contains(hits[0].Text, "latest") {
		t.Fatalf("SearchPrompts = %+v", hits)
	}
	if all := s.SearchPrompts("", 1); len(all) != 1 || all[0].Time.Before(t1) {
		t.Fatalf("SearchPrompts limit=1 = %+v", all)
	}
}

func TestSubagentFoldingAndUnpricedCost(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)

	writeTranscript(t, dir, "parent",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": now.Add(-20 * time.Minute).Format(time.RFC3339),
			"content":    "delegate work",
		}),
		mustJSON(t, map[string]any{
			"source":            "MODEL",
			"type":              "PLANNER_RESPONSE",
			"created_at":        now.Add(-15 * time.Minute).Format(time.RFC3339),
			"model":             "gemini-2.5-pro",
			"input_tokens":      100,
			"output_tokens":     50,
			"cache_read_tokens": 20,
			"content":           "spawning",
		}),
	)
	writeSubagentMeta(t, dir, "parent", "c1.json", map[string]any{
		"conversationId": "child-1",
		"subagentDescriptor": map[string]any{
			"typeName": "research",
			"role":     "Codebase Researcher",
		},
		"state":         "SUBAGENT_STATE_DONE",
		"workspaceUris": []string{"file:///repo/subagent-ws"},
	})
	writeSubagentMeta(t, dir, "parent", "c2.json", map[string]any{
		"conversationId": "child-2",
		"subagentDescriptor": map[string]any{
			"typeName": "self",
			"role":     "Worker",
		},
		"state": "SUBAGENT_STATE_DONE",
	})

	writeTranscript(t, dir, "child-1",
		mustJSON(t, map[string]any{
			"source":            "MODEL",
			"type":              "PLANNER_RESPONSE",
			"created_at":        now.Add(-10 * time.Minute).Format(time.RFC3339),
			"model":             "gemini-2.5-flash",
			"input_tokens":      500,
			"output_tokens":     100,
			"cache_read_tokens": 50,
		}),
	)
	writeTranscript(t, dir, "child-2",
		mustJSON(t, map[string]any{
			"source":            "MODEL",
			"type":              "PLANNER_RESPONSE",
			"created_at":        now.Add(-5 * time.Minute).Format(time.RFC3339),
			"model":             "unpriced-model",
			"input_tokens":      300,
			"output_tokens":     80,
			"cache_read_tokens": 10,
		}),
	)

	// Also verify cycle safety between two subagents (or self reference).
	writeSubagentMeta(t, dir, "child-1", "self.json", map[string]any{
		"conversationId": "parent",
	})

	s, err := New(Options{
		AgyDir: dir,
		Prices: map[string]Price{
			"gemini-2.5-pro":   {Input: 1, Output: 2, CacheRead: 0.1},
			"gemini-2.5-flash": {Input: 0.5, Output: 1, CacheRead: 0.05},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Close() }()
	waitReady(t, s)

	sessions := s.Sessions()
	if len(sessions) != 1 || sessions[0].ID != "parent" {
		t.Fatalf("Sessions = %+v, want only [parent]", sessions)
	}
	if _, ok := s.Session("child-1"); ok {
		t.Fatal("child-1 should be excluded from top-level sessions")
	}

	p := sessions[0]
	if p.ProjectDir != "/repo/subagent-ws" {
		t.Errorf("ProjectDir = %q, want /repo/subagent-ws", p.ProjectDir)
	}
	if len(p.Subagents) != 2 {
		t.Fatalf("len(Subagents) = %d, want 2", len(p.Subagents))
	}
	// Sorted by LastActivity desc: child-2 (-5m) before child-1 (-10m).
	if p.Subagents[0].ID != "child-2" || p.Subagents[0].Description != "Worker" ||
		p.Subagents[1].ID != "child-1" || p.Subagents[1].Type != "research" {
		t.Errorf("Subagents = %+v", p.Subagents)
	}
	if p.Usage["gemini-2.5-flash"].Input != 500 || p.Usage["unpriced-model"].Input != 300 {
		t.Errorf("folded Usage = %+v", p.Usage)
	}
	// Because child-2 used unpriced-model, CostKind must be CostNone.
	if p.CostKind != core.CostNone || p.CostUSD != 0 {
		t.Errorf("Cost = (%v, %q), want (0, none)", p.CostUSD, p.CostKind)
	}

	// Daily should include subagent tokens folded into parent.
	daily := s.Daily(2)
	if len(daily) != 2 {
		t.Fatalf("len(Daily) = %d, want 2", len(daily))
	}
	today := daily[1]
	if today.Sessions != 1 || !slices.Equal(today.SessionIDs, []string{"parent"}) {
		t.Errorf("today = %+v", today)
	}
	if today.Usage["gemini-2.5-flash"].Input != 500 || today.Usage["unpriced-model"].Input != 300 {
		t.Errorf("today.Usage = %+v", today.Usage)
	}
	if s.Daily(0) != nil {
		t.Error("Daily(0) should be nil")
	}
}

func TestLiveWatchAndPollingFallback(t *testing.T) {
	dir := t.TempDir()
	p := writeTranscript(t, dir, "live-1",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": time.Now().UTC().Format(time.RFC3339),
			"content":    "initial prompt",
		}),
	)

	s, err := New(Options{AgyDir: dir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = s.Close() }()
	waitReady(t, s)

	events, cancel := s.Subscribe()
	defer cancel()

	// Append a new planner response and wait for fsnotify event.
	appendTranscript(t, p, mustJSON(t, map[string]any{
		"source":            "MODEL",
		"type":              "PLANNER_RESPONSE",
		"created_at":        time.Now().UTC().Format(time.RFC3339),
		"model":             "gemini-2.5-pro",
		"input_tokens":      42,
		"output_tokens":     8,
		"cache_read_tokens": 0,
		"content":           "reply",
	}))

	deadline := time.After(3 * time.Second)
	var gotEntries, gotSessions bool
	for !gotEntries || !gotSessions {
		select {
		case ev := <-events:
			if ev.Kind == core.EntriesChanged && ev.SessionID == "live-1" {
				gotEntries = true
			}
			if ev.Kind == core.SessionsChanged {
				gotSessions = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for watch events (entries=%v, sessions=%v)", gotEntries, gotSessions)
		}
	}

	sess, ok := s.Session("live-1")
	if !ok || sess.Messages != 1 {
		t.Fatalf("updated session = %+v, ok=%v", sess, ok)
	}

	// Verify polling fallback when fsnotify is disabled.
	pollStore, err := newStore(Options{AgyDir: dir}, tuning{
		debounce: 10 * time.Millisecond,
		poll:     30 * time.Millisecond,
		noWatch:  true,
	})
	if err != nil {
		t.Fatalf("newStore poll: %v", err)
	}
	waitReady(t, pollStore)
	if st := pollStore.Stats(); st.Watching || st.Watches != 0 {
		t.Fatalf("poll Stats = %+v", st)
	}

	pollEvents, pollCancel := pollStore.Subscribe()
	defer pollCancel()

	writeTranscript(t, dir, "live-2",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": time.Now().UTC().Format(time.RFC3339),
			"content":    "polled session",
		}),
	)

	select {
	case <-pollEvents:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for poll event")
	}
	if _, ok := pollStore.Session("live-2"); !ok {
		t.Fatal("pollStore did not pick up live-2")
	}

	// Close idempotency and closed subscription behavior.
	if err := pollStore.Close(); err != nil {
		t.Fatalf("Close 1: %v", err)
	}
	if err := pollStore.Close(); err != nil {
		t.Fatalf("Close 2: %v", err)
	}
	closedCh, closedCancel := pollStore.Subscribe()
	closedCancel()
	if _, open := <-closedCh; open {
		t.Fatal("Subscribe after Close should return a closed channel")
	}
}

func TestStoreConcurrency(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	p := writeTranscript(t, dir, "conc-1",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": now.Format(time.RFC3339),
			"content":    "hello concurrent world",
		}),
	)

	s, err := New(Options{AgyDir: dir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	waitReady(t, s)

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := range 25 {
				_ = s.Sessions()
				_, _ = s.Session("conc-1")
				_, _ = s.Entries("conc-1", 5)
				_ = s.SearchPrompts("hello", 5)
				_ = s.Daily(3)
				_ = s.Stats()
				if n == 0 && j%5 == 0 {
					appendTranscript(t, p, mustJSON(t, map[string]any{
						"source":        "MODEL",
						"type":          "PLANNER_RESPONSE",
						"created_at":    time.Now().UTC().Format(time.RFC3339Nano),
						"model":         "gemini-2.5-pro",
						"input_tokens":  10,
						"output_tokens": 5,
						"content":       "step",
					}))
				}
			}
		}(i)
	}
	wg.Wait()
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestSymlinksSkipped(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	p := Paths{Dir: dir}

	// Real session so brain/ exists and has one legitimate transcript.
	writeTranscript(t, dir, "real-conv", "{}")

	// Symlinked transcript.jsonl inside a real brain dir must be skipped.
	outsideTranscript := filepath.Join(outside, "secret.jsonl")
	if err := os.WriteFile(outsideTranscript, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symTranscript := p.TranscriptPath("sym-file-conv")
	if err := os.MkdirAll(filepath.Dir(symTranscript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideTranscript, symTranscript); err != nil {
		t.Fatalf("Symlink transcript: %v", err)
	}

	// Symlinked brain/<id> directory must be skipped.
	outsideBrainConv := filepath.Join(outside, "sym-dir-target")
	outsideTargetTranscript := filepath.Join(outsideBrainConv, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(outsideTargetTranscript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideTargetTranscript, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideBrainConv, filepath.Join(p.BrainDir(), "sym-dir-conv")); err != nil {
		t.Fatalf("Symlink brain dir: %v", err)
	}

	tfs, err := p.Transcripts()
	if err != nil {
		t.Fatalf("Transcripts: %v", err)
	}
	if len(tfs) != 1 || tfs[0].SessionID != "real-conv" {
		t.Fatalf("Transcripts = %+v, want only [real-conv]", tfs)
	}

	// openRegular must reject symlinked files directly.
	if f, _, err := openRegular(symTranscript); err == nil {
		_ = f.Close()
		t.Fatal("openRegular(symlink) succeeded, want error")
	}

	// Symlinked subagents/*.json must be skipped.
	subDir := p.SubagentsDir("real-conv")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideMeta := filepath.Join(outside, "sub.json")
	if err := os.WriteFile(outsideMeta, []byte(`{"conversationId":"leaked"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideMeta, filepath.Join(subDir, "sym.json")); err != nil {
		t.Fatalf("Symlink subagent meta: %v", err)
	}
	writeSubagentMeta(t, dir, "real-conv", "real.json", map[string]any{"conversationId": "legit"})

	metas, err := ReadSubagentMetas(subDir)
	if err != nil {
		t.Fatalf("ReadSubagentMetas: %v", err)
	}
	if len(metas) != 1 || metas[0].ConversationID != "legit" {
		t.Fatalf("ReadSubagentMetas = %+v, want only [legit]", metas)
	}
}

func TestFirstFileURIPathValidation(t *testing.T) {
	tests := []struct {
		name string
		uris []string
		want string
	}{
		{
			name: "rejects non-empty host",
			uris: []string{"file://remote/path"},
			want: "",
		},
		{
			name: "rejects escaped control char",
			uris: []string{"file:///tmp/%1b[31mfoo"},
			want: "",
		},
		{
			name: "rejects DEL control char",
			uris: []string{"file:///tmp/%7ffoo"},
			want: "",
		},
		{
			name: "rejects empty path",
			uris: []string{"file://"},
			want: "",
		},
		{
			name: "skips invalid and cleans valid path",
			uris: []string{"file://remote/path", "file:///tmp/%1bbad", "file:///work/a/b/../repo"},
			want: "/work/a/repo",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := firstFileURIPath(tt.uris); got != tt.want {
				t.Errorf("firstFileURIPath(%v) = %q, want %q", tt.uris, got, tt.want)
			}
		})
	}
}

func TestZeroTokenPlannerResponsePreservesContextTokens(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)

	tp := writeTranscript(t, dir, "ctx-keep",
		mustJSON(t, map[string]any{
			"source":            "MODEL",
			"type":              "PLANNER_RESPONSE",
			"created_at":        now.Add(-2 * time.Minute).Format(time.RFC3339),
			"model":             "gemini-2.5-pro",
			"input_tokens":      1200,
			"cache_read_tokens": 300,
			"output_tokens":     100,
			"content":           "step 1",
		}),
		mustJSON(t, map[string]any{
			"source":            "MODEL",
			"type":              "PLANNER_RESPONSE",
			"created_at":        now.Add(-time.Minute).Format(time.RFC3339),
			"model":             "gemini-2.5-pro",
			"input_tokens":      0,
			"cache_read_tokens": 0,
			"output_tokens":     25,
			"content":           "step 2",
		}),
	)

	pt, err := parseTranscript("ctx-keep", tp)
	if err != nil {
		t.Fatalf("parseTranscript: %v", err)
	}
	if pt.session.ContextTokens != 1500 {
		t.Fatalf("ContextTokens = %d, want 1500 (not clobbered by 0-token response)", pt.session.ContextTokens)
	}
}

func TestScanJSONLBoundsAndParseEntriesLimit(t *testing.T) {
	dir := t.TempDir()

	// Oversized line (> maxLine) should be skipped without failing, while surrounding lines parse.
	oversized := `{"type":"PLANNER_RESPONSE","content":"` + strings.Repeat("x", 2048) + `"}`
	tp := writeTranscript(t, dir, "bounded",
		mustJSON(t, map[string]any{"source": "USER_EXPLICIT", "type": "USER_INPUT", "content": "before"}),
		oversized,
		mustJSON(t, map[string]any{"source": "USER_EXPLICIT", "type": "USER_INPUT", "content": "after"}),
	)

	var got []string
	_, lines, skipped, err := scanJSONLBounded(tp, 16*1024, 512, func(l wireLine) {
		got = append(got, l.Content)
	})
	if err != nil {
		t.Fatalf("scanJSONLBounded: %v", err)
	}
	if lines != 3 || skipped != 1 || !slices.Equal(got, []string{"before", "after"}) {
		t.Fatalf("got=%v lines=%d skipped=%d", got, lines, skipped)
	}

	// Exceeding maxBytes returns an error.
	if _, _, _, err := scanJSONLBounded(tp, 64, 512, func(wireLine) {}); err == nil {
		t.Fatal("expected error when transcript exceeds maxBytes")
	}

	// parseEntries with limit > 0 compacts and returns exact trailing entries.
	var many []string
	for i := range 25 {
		many = append(many, mustJSON(t, map[string]any{
			"source":  "USER_EXPLICIT",
			"type":    "USER_INPUT",
			"content": fmt.Sprintf("msg-%02d", i),
		}))
	}
	tpMany := writeTranscript(t, dir, "many", many...)
	entries, err := parseEntries(tpMany, 5)
	if err != nil {
		t.Fatalf("parseEntries: %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("len(entries) = %d, want 5", len(entries))
	}
	for i, e := range entries {
		want := fmt.Sprintf("msg-%02d", 20+i)
		if e.Text != want {
			t.Errorf("entries[%d].Text = %q, want %q", i, e.Text, want)
		}
	}
}

type fakeProcessFinder struct {
	mu   sync.Mutex
	proc agyProcess
	ok   bool
}

func (f *fakeProcessFinder) set(proc agyProcess, ok bool) {
	f.mu.Lock()
	f.proc = proc
	f.ok = ok
	f.mu.Unlock()
}

func (f *fakeProcessFinder) Find() (agyProcess, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.proc, f.ok
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func TestLiveSessionDetection(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	t.Run("states with active process and without process", func(t *testing.T) {
		dir := t.TempDir()
		// 1. RUNNING step (within runningWindow, even older than liveWindow, and followed by empty-status line) -> StatusBusy when process is active.
		writeTranscript(t, dir, "running-old",
			mustJSON(t, map[string]any{
				"source":     "USER_EXPLICIT",
				"type":       "USER_INPUT",
				"created_at": base.Add(-10 * time.Minute).Format(time.RFC3339),
				"status":     "DONE",
				"content":    "do work",
			}),
			mustJSON(t, map[string]any{
				"source":     "MODEL",
				"type":       "PLANNER_RESPONSE",
				"created_at": base.Add(-8 * time.Minute).Format(time.RFC3339),
				"status":     "RUNNING",
				"content":    "working",
			}),
			mustJSON(t, map[string]any{
				"source":  "SYSTEM",
				"type":    "SYSTEM_MESSAGE",
				"content": "trailing metadata without status",
			}),
		)
		// 1b. Stale crashed RUNNING step older than runningWindow (> 30m) -> Live == nil (StatusEnded).
		writeTranscript(t, dir, "running-stale",
			mustJSON(t, map[string]any{
				"source":     "MODEL",
				"type":       "PLANNER_RESPONSE",
				"created_at": base.Add(-35 * time.Minute).Format(time.RFC3339),
				"status":     "RUNNING",
				"content":    "crashed mid-turn",
			}),
		)
		// 2. Recent DONE step within busyWindow (<= 15s) -> StatusBusy.
		writeTranscript(t, dir, "recent-done",
			mustJSON(t, map[string]any{
				"source":     "MODEL",
				"type":       "PLANNER_RESPONSE",
				"created_at": base.Add(-10 * time.Second).Format(time.RFC3339),
				"status":     "DONE",
				"content":    "just finished",
			}),
		)
		// 3. DONE step between busyWindow (15s) and liveWindow (5m) -> StatusIdle.
		writeTranscript(t, dir, "idle-done",
			mustJSON(t, map[string]any{
				"source":     "MODEL",
				"type":       "PLANNER_RESPONSE",
				"created_at": base.Add(-2 * time.Minute).Format(time.RFC3339),
				"status":     "DONE",
				"content":    "waiting",
			}),
		)
		// 4. Stale DONE step older than liveWindow (> 5m) -> Live == nil (StatusEnded).
		writeTranscript(t, dir, "stale-done",
			mustJSON(t, map[string]any{
				"source":     "MODEL",
				"type":       "PLANNER_RESPONSE",
				"created_at": base.Add(-6 * time.Minute).Format(time.RFC3339),
				"status":     "DONE",
				"content":    "old",
			}),
		)

		procs := &fakeProcessFinder{proc: agyProcess{PID: 4242, Name: "agy"}, ok: true}
		clock := &fakeClock{now: base}
		s, err := newStore(Options{AgyDir: dir}, tuning{
			noWatch: true,
			poll:    time.Hour,
			procs:   procs,
			now:     clock.Now,
		})
		if err != nil {
			t.Fatalf("newStore: %v", err)
		}
		defer func() { _ = s.Close() }()
		waitReady(t, s)

		got, ok := s.Session("running-old")
		if !ok || got.Live == nil || got.Status() != core.StatusBusy || got.Live.PID != 4242 || got.Live.Name != "agy" || got.Live.Kind != "interactive" {
			t.Fatalf("running-old = %+v (ok=%v), want Busy live PID 4242", got.Live, ok)
		}
		if !got.Live.StartedAt.Equal(base.Add(-10*time.Minute)) || !got.Live.StatusSince.Equal(base.Add(-8*time.Minute)) {
			t.Errorf("running-old timestamps = %+v", got.Live)
		}

		// Mutating returned Live snapshot must not mutate store state.
		got.Live.Status = core.StatusEnded
		got.Live.PID = 1
		fresh, _ := s.Session("running-old")
		if fresh.Live.Status != core.StatusBusy || fresh.Live.PID != 4242 {
			t.Fatalf("store mutated through Live snapshot: %+v", fresh.Live)
		}

		if got, ok := s.Session("running-stale"); !ok || got.Live != nil || got.Status() != core.StatusEnded {
			t.Fatalf("running-stale = %+v (ok=%v), want Live == nil", got.Live, ok)
		}
		if got, ok := s.Session("recent-done"); !ok || got.Live == nil || got.Status() != core.StatusBusy {
			t.Fatalf("recent-done = %+v (ok=%v), want StatusBusy", got.Live, ok)
		}
		if got, ok := s.Session("idle-done"); !ok || got.Live == nil || got.Status() != core.StatusIdle {
			t.Fatalf("idle-done = %+v (ok=%v), want StatusIdle", got.Live, ok)
		}
		if got, ok := s.Session("stale-done"); !ok || got.Live != nil || got.Status() != core.StatusEnded {
			t.Fatalf("stale-done = %+v (ok=%v), want Live == nil", got.Live, ok)
		}

		// With no agy process running, even recent/RUNNING sessions must have Live == nil.
		events, cancel := s.Subscribe()
		defer cancel()
		procs.set(agyProcess{}, false)
		select {
		case s.kick <- struct{}{}:
		default:
		}
		select {
		case ev := <-events:
			if ev.Kind != core.SessionsChanged {
				t.Fatalf("expected SessionsChanged, got %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for SessionsChanged after process exit")
		}
		for _, id := range []string{"running-old", "recent-done", "idle-done", "stale-done"} {
			if got, ok := s.Session(id); !ok || got.Live != nil || got.Status() != core.StatusEnded {
				t.Errorf("%s without process: Live = %+v (ok=%v), want nil", id, got.Live, ok)
			}
		}
	})

	t.Run("transitions and process exit publish SessionsChanged on poll", func(t *testing.T) {
		dir := t.TempDir()
		writeTranscript(t, dir, "live-trans",
			mustJSON(t, map[string]any{
				"source":     "MODEL",
				"type":       "PLANNER_RESPONSE",
				"created_at": base.Format(time.RFC3339),
				"status":     "DONE",
				"content":    "hi",
			}),
		)

		procs := &fakeProcessFinder{proc: agyProcess{PID: 777, Name: "agy"}, ok: true}
		clock := &fakeClock{now: base.Add(5 * time.Second)}
		s, err := newStore(Options{AgyDir: dir}, tuning{
			noWatch: true,
			poll:    20 * time.Millisecond,
			procs:   procs,
			now:     clock.Now,
		})
		if err != nil {
			t.Fatalf("newStore: %v", err)
		}
		defer func() { _ = s.Close() }()
		waitReady(t, s)

		if got, _ := s.Session("live-trans"); got.Status() != core.StatusBusy {
			t.Fatalf("initial status = %s, want busy", got.Status())
		}

		events, cancel := s.Subscribe()
		defer cancel()

		waitStatus := func(want core.Status) {
			t.Helper()
			deadline := time.After(2 * time.Second)
			for {
				select {
				case ev := <-events:
					if ev.Kind == core.EntriesChanged {
						t.Fatalf("unexpected EntriesChanged event when transcript did not change: %+v", ev)
					}
					if ev.Kind == core.SessionsChanged && ev.SessionID == "live-trans" {
						if got, ok := s.Session("live-trans"); ok && got.Status() == want {
							return
						}
					}
				case <-deadline:
					got, _ := s.Session("live-trans")
					t.Fatalf("timed out waiting for status %s (current=%s, live=%+v)", want, got.Status(), got.Live)
				}
			}
		}

		// Busy -> Idle via clock advancing past busyWindow without transcript edits.
		clock.Set(base.Add(30 * time.Second))
		waitStatus(core.StatusIdle)

		// Idle -> Ended when agy process exits without transcript edits.
		procs.set(agyProcess{}, false)
		waitStatus(core.StatusEnded)
	})
}

type fakeResourceSampler struct {
	res *core.Resources
}

func (f fakeResourceSampler) Sample(int) *core.Resources {
	if f.res == nil {
		return nil
	}
	cp := *f.res
	return &cp
}

func TestModelContextWindowLookup(t *testing.T) {
	tests := []struct {
		model string
		want  int64
	}{
		{"gemini-4-neon-medium", 1_048_576},
		{"gemini-3-pro", 1_048_576},
		{"gemini-2.5-pro", 1_048_576},
		{"gemini-2.0-flash", 1_048_576},
		{"gemini-1.5-pro-002", 1_048_576},
		{"gemini-1.5-flash", 1_048_576},
		{"claude-opus-4-6", 200_000},
		{"claude-opus-5", 200_000},
		{"claude-sonnet-4-5", 200_000},
		{"claude-haiku-4-5", 200_000},
		{"claude-3-7-sonnet", 200_000},
		{"claude-3-5-haiku", 200_000},
		{"unknown-model", 0},
		{"", 0},
	}
	for _, tt := range tests {
		if got := contextWindow(tt.model); got != tt.want {
			t.Errorf("contextWindow(%q) = %d, want %d", tt.model, got, tt.want)
		}
	}

	dir := t.TempDir()
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	writeTranscript(t, dir, "gem-sess",
		mustJSON(t, map[string]any{
			"source":            "MODEL",
			"type":              "PLANNER_RESPONSE",
			"created_at":        base.Format(time.RFC3339),
			"model":             "gemini-4-neon-medium",
			"input_tokens":      524_288,
			"cache_read_tokens": 0,
			"output_tokens":     100,
			"content":           "ok",
		}),
	)
	s, err := newStore(Options{AgyDir: dir}, tuning{noWatch: true, poll: time.Hour})
	if err != nil {
		t.Fatalf("newStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	waitReady(t, s)

	sess, ok := s.Session("gem-sess")
	if !ok {
		t.Fatal("gem-sess not found")
	}
	if sess.ContextWindow != 1_048_576 {
		t.Fatalf("ContextWindow = %d, want 1048576", sess.ContextWindow)
	}
	pct, ok := sess.ContextPercent()
	if !ok || pct != 50 {
		t.Fatalf("ContextPercent() = (%v, %v), want (50, true)", pct, ok)
	}
}

func TestCloneSessionDeepCopiesResources(t *testing.T) {
	orig := core.Session{
		ID: "s1",
		Live: &core.Live{
			PID:       123,
			Resources: &core.Resources{CPUPercent: 12.5, RSSBytes: 4096, ProcCount: 2},
		},
	}
	cloned := cloneSession(orig)
	cloned.Live.Resources.CPUPercent = 99.9
	cloned.Live.Resources.RSSBytes = 1
	cloned.Live.Resources.ProcCount = 99

	if orig.Live.Resources.CPUPercent != 12.5 || orig.Live.Resources.RSSBytes != 4096 || orig.Live.Resources.ProcCount != 2 {
		t.Fatalf("mutating clone modified original Resources: %+v", orig.Live.Resources)
	}
}

func TestStorePopulatesResourcesAndSubagentEntries(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	writeTranscript(t, dir, "parent-1",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": base.Format(time.RFC3339),
			"content":    "delegate",
		}),
		mustJSON(t, map[string]any{
			"source":        "MODEL",
			"type":          "PLANNER_RESPONSE",
			"created_at":    base.Add(time.Second).Format(time.RFC3339),
			"model":         "gemini-4-neon-medium",
			"input_tokens":  100,
			"output_tokens": 50,
			"content":       "delegating",
		}),
	)
	writeTranscript(t, dir, "sub-1",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": base.Add(2 * time.Second).Format(time.RFC3339),
			"content":    "sub prompt",
		}),
		mustJSON(t, map[string]any{
			"source":        "MODEL",
			"type":          "PLANNER_RESPONSE",
			"created_at":    base.Add(3 * time.Second).Format(time.RFC3339),
			"model":         "gemini-4-neon-medium",
			"input_tokens":  20,
			"output_tokens": 10,
			"content":       "sub answer",
		}),
	)
	writeSubagentMeta(t, dir, "parent-1", "sub-1.json", map[string]any{
		"conversationId": "sub-1",
		"subagentDescriptor": map[string]any{
			"typeName": "research",
			"role":     "Explorer",
		},
	})

	// Symlinked conversation directory must still be rejected by Entries.
	outsideDir := t.TempDir()
	outsideLogs := filepath.Join(outsideDir, ".system_generated", "logs")
	if err := os.MkdirAll(outsideLogs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideLogs, "transcript.jsonl"), []byte(`{"type":"USER_INPUT","content":"leak"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(Paths{Dir: dir}.BrainDir(), "sym-sub")); err != nil {
		t.Fatal(err)
	}

	clock := &fakeClock{now: base.Add(5 * time.Second)}
	procs := &fakeProcessFinder{proc: agyProcess{PID: 555, Name: "agy"}, ok: true}
	res := fakeResourceSampler{res: &core.Resources{CPUPercent: 33.3, RSSBytes: 8192, ProcCount: 3}}

	s, err := newStore(Options{AgyDir: dir}, tuning{
		noWatch:   true,
		poll:      time.Hour,
		procs:     procs,
		resources: res,
		now:       clock.Now,
	})
	if err != nil {
		t.Fatalf("newStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	waitReady(t, s)

	// Subagent should not be a top-level session, but Live.Resources is populated on parent-1.
	if _, ok := s.Session("sub-1"); ok {
		t.Fatal("sub-1 should not be a top-level session")
	}
	parent, ok := s.Session("parent-1")
	if !ok || parent.Live == nil || parent.Live.Resources == nil {
		t.Fatalf("parent-1 Live.Resources missing: %+v", parent.Live)
	}
	if parent.Live.Resources.CPUPercent != 33.3 || parent.Live.Resources.RSSBytes != 8192 || parent.Live.Resources.ProcCount != 3 {
		t.Fatalf("parent-1 Resources = %+v", parent.Live.Resources)
	}
	// Snapshot isolation on Resources.
	parent.Live.Resources.CPUPercent = 0
	fresh, _ := s.Session("parent-1")
	if fresh.Live.Resources.CPUPercent != 33.3 {
		t.Fatalf("snapshot mutation reached store: %+v", fresh.Live.Resources)
	}

	// Subagent Entries(id, limit) must succeed.
	subEnts, err := s.Entries("sub-1", 0)
	if err != nil || len(subEnts) != 2 || subEnts[0].Text != "sub prompt" || subEnts[1].Text != "sub answer" {
		t.Fatalf("Entries(sub-1) = %+v, err=%v", subEnts, err)
	}
	limited, err := s.Entries("sub-1", 1)
	if err != nil || len(limited) != 1 || limited[0].Text != "sub answer" {
		t.Fatalf("Entries(sub-1, 1) = %+v, err=%v", limited, err)
	}

	// Uncached regular-file transcript added after initial scan also resolves via TranscriptPath fallback.
	writeTranscript(t, dir, "late-sub",
		mustJSON(t, map[string]any{"source": "USER_EXPLICIT", "type": "USER_INPUT", "content": "late"}),
	)
	lateEnts, err := s.Entries("late-sub", 0)
	if err != nil || len(lateEnts) != 1 || lateEnts[0].Text != "late" {
		t.Fatalf("Entries(late-sub) = %+v, err=%v", lateEnts, err)
	}

	// Traversal and symlinked dirs must return ErrUnknownSession.
	for _, bad := range []string{"", ".", "..", "../parent-1", "a/b", `a\b`, "sym-sub"} {
		if _, err := s.Entries(bad, 0); !errors.Is(err, ErrUnknownSession) {
			t.Errorf("Entries(%q) err = %v, want ErrUnknownSession", bad, err)
		}
	}
}

func TestTransientParseErrorRetainsSession(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	tp := writeTranscript(t, dir, "keep-1",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": now.Format(time.RFC3339),
			"content":    "initial prompt",
		}),
	)

	const (
		failNone int32 = iota
		failTransient
		failNotExist
	)
	var (
		failMode atomic.Int32
		parsedCh = make(chan struct{}, 8)
	)
	s, err := newStore(Options{AgyDir: dir}, tuning{
		noWatch: true,
		poll:    time.Hour,
		parse: func(id, path string) (parsedTranscript, error) {
			defer func() {
				select {
				case parsedCh <- struct{}{}:
				default:
				}
			}()
			switch failMode.Load() {
			case failTransient:
				return parsedTranscript{}, errors.New("transient io error")
			case failNotExist:
				return parsedTranscript{}, fmt.Errorf("vanished: %w", fs.ErrNotExist)
			default:
				return parseTranscript(id, path)
			}
		},
	})
	if err != nil {
		t.Fatalf("newStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	waitReady(t, s)
	<-parsedCh

	sess, ok := s.Session("keep-1")
	if !ok || sess.Turns != 1 {
		t.Fatalf("initial Session(keep-1) = %+v, ok=%v", sess, ok)
	}

	events, cancel := s.Subscribe()
	defer cancel()

	appendTranscript(t, tp, mustJSON(t, map[string]any{
		"source":     "USER_EXPLICIT",
		"type":       "USER_INPUT",
		"created_at": now.Add(time.Second).Format(time.RFC3339),
		"content":    "second prompt",
	}))
	failMode.Store(failTransient)
	s.kick <- struct{}{}
	select {
	case <-parsedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for scan with transient error")
	}
	s.kick <- struct{}{}
	select {
	case <-parsedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for barrier scan")
	}

	retained, ok := s.Session("keep-1")
	if !ok || retained.Turns != 1 {
		t.Fatalf("session dropped or mutated on transient error: %+v, ok=%v", retained, ok)
	}
	select {
	case ev := <-events:
		t.Fatalf("unexpected event during transient error retention: %+v", ev)
	default:
	}

	failMode.Store(failNone)
	s.kick <- struct{}{}
	deadline := time.After(2 * time.Second)
	var gotEntries, gotSessions bool
	for !gotEntries || !gotSessions {
		select {
		case ev := <-events:
			if ev.Kind == core.EntriesChanged && ev.SessionID == "keep-1" {
				gotEntries = true
			}
			if ev.Kind == core.SessionsChanged && ev.SessionID == "keep-1" {
				gotSessions = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for recovery events (entries=%v, sessions=%v)", gotEntries, gotSessions)
		}
	}
	if updated, ok := s.Session("keep-1"); !ok || updated.Turns != 2 {
		t.Fatalf("recovered Session(keep-1) = %+v, ok=%v", updated, ok)
	}

	appendTranscript(t, tp, mustJSON(t, map[string]any{
		"source":     "USER_EXPLICIT",
		"type":       "USER_INPUT",
		"created_at": now.Add(2 * time.Second).Format(time.RFC3339),
		"content":    "third prompt",
	}))
	failMode.Store(failNotExist)
	s.kick <- struct{}{}
	select {
	case ev := <-events:
		if ev.Kind != core.SessionsChanged || ev.SessionID != "keep-1" {
			t.Fatalf("expected SessionsChanged for vanished session, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SessionsChanged on ErrNotExist")
	}
	if _, ok := s.Session("keep-1"); ok {
		t.Fatal("keep-1 should be removed on fs.ErrNotExist")
	}

	if os.Geteuid() != 0 {
		dir2 := t.TempDir()
		tp2 := writeTranscript(t, dir2, "perm-1",
			mustJSON(t, map[string]any{
				"source":     "USER_EXPLICIT",
				"type":       "USER_INPUT",
				"created_at": now.Format(time.RFC3339),
				"content":    "ok",
			}),
		)
		s2, err := newStore(Options{AgyDir: dir2}, tuning{noWatch: true, poll: time.Hour})
		if err != nil {
			t.Fatalf("newStore real chmod: %v", err)
		}
		defer func() {
			_ = os.Chmod(tp2, 0o644)
			_ = s2.Close()
		}()
		waitReady(t, s2)
		if _, ok := s2.Session("perm-1"); !ok {
			t.Fatal("perm-1 missing after initial scan")
		}
		evCh2, cancel2 := s2.Subscribe()
		defer cancel2()

		appendTranscript(t, tp2, mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": now.Add(time.Second).Format(time.RFC3339),
			"content":    "unreadable",
		}))
		if err := os.Chmod(tp2, 0o000); err != nil {
			t.Fatal(err)
		}
		writeTranscript(t, dir2, "perm-barrier",
			mustJSON(t, map[string]any{
				"source":     "USER_EXPLICIT",
				"type":       "USER_INPUT",
				"created_at": now.Add(2 * time.Second).Format(time.RFC3339),
				"content":    "barrier",
			}),
		)
		s2.kick <- struct{}{}
		deadline2 := time.After(2 * time.Second)
	waitBarrier:
		for {
			select {
			case ev := <-evCh2:
				if ev.SessionID == "perm-1" {
					t.Fatalf("unexpected event for perm-1 on EACCES: %+v", ev)
				}
				if ev.Kind == core.SessionsChanged && ev.SessionID == "perm-barrier" {
					break waitBarrier
				}
			case <-deadline2:
				t.Fatal("timed out waiting for EACCES barrier scan")
			}
		}
		if got, ok := s2.Session("perm-1"); !ok || got.Turns != 1 {
			t.Fatalf("perm-1 dropped or altered on EACCES: %+v, ok=%v", got, ok)
		}
	}
}

func TestSubagentEntriesChangedNotification(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)

	writeTranscript(t, dir, "parent-1",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": now.Add(-time.Minute).Format(time.RFC3339),
			"content":    "delegate",
		}),
	)
	subPath := writeTranscript(t, dir, "sub-1",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": now.Add(-30 * time.Second).Format(time.RFC3339),
			"content":    "sub task",
		}),
	)
	writeSubagentMeta(t, dir, "parent-1", "sub-1.json", map[string]any{
		"conversationId": "sub-1",
		"subagentDescriptor": map[string]any{
			"typeName": "research",
			"role":     "Explorer",
		},
	})

	s, err := newStore(Options{AgyDir: dir}, tuning{
		debounce: 10 * time.Millisecond,
		poll:     time.Hour,
	})
	if err != nil {
		t.Fatalf("newStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	waitReady(t, s)

	if _, ok := s.Session("sub-1"); ok {
		t.Fatal("sub-1 should not be a top-level session")
	}

	events, cancel := s.Subscribe()
	defer cancel()

	appendTranscript(t, subPath, mustJSON(t, map[string]any{
		"source":        "MODEL",
		"type":          "PLANNER_RESPONSE",
		"created_at":    now.Format(time.RFC3339),
		"model":         "gemini-2.5-pro",
		"input_tokens":  100,
		"output_tokens": 50,
		"content":       "sub reply",
	}))

	deadline := time.After(3 * time.Second)
	var gotSubEntries, gotParentSessions bool
	for !gotSubEntries || !gotParentSessions {
		select {
		case ev := <-events:
			if ev.Kind == core.EntriesChanged && ev.SessionID == "sub-1" {
				gotSubEntries = true
			}
			if ev.Kind == core.SessionsChanged && ev.SessionID == "parent-1" {
				gotParentSessions = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for subagent events (subEntries=%v, parentSessions=%v)",
				gotSubEntries, gotParentSessions)
		}
	}

	ents, err := s.Entries("sub-1", 0)
	if err != nil || len(ents) != 2 || ents[1].Text != "sub reply" {
		t.Fatalf("Entries(sub-1) = %+v, err=%v", ents, err)
	}
}

func TestWatchIgnoresArtifactSubtreesAndUnrelatedFiles(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)

	writeTranscript(t, dir, "sess-1",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": now.Format(time.RFC3339),
			"content":    "hello",
		}),
	)
	brain := Paths{Dir: dir}.BrainDir()
	for _, d := range []string{
		filepath.Join(brain, "sess-1", "artifacts", "nested", "deep"),
		filepath.Join(brain, "sess-1", ".system_generated", "captures", "v1"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	s, err := newStore(Options{AgyDir: dir}, tuning{
		debounce: 10 * time.Millisecond,
		poll:     time.Hour,
	})
	if err != nil {
		t.Fatalf("newStore: %v", err)
	}
	defer func() { _ = s.Close() }()
	waitReady(t, s)

	assertNoIgnoredWatches := func() {
		t.Helper()
		for _, w := range s.w.WatchList() {
			for _, bad := range []string{"artifacts", "nested", "deep", "captures", "browser", "v1"} {
				if strings.Contains(w, bad) {
					t.Fatalf("unexpected watch on %q", w)
				}
			}
		}
	}
	assertNoIgnoredWatches()

	ignoredDirs := []string{
		filepath.Join(brain, "sess-1", "artifacts_new", "sub", "deep"),
		filepath.Join(brain, "sess-1", ".system_generated", "browser"),
	}
	for _, d := range ignoredDirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ignoredFiles := []string{
		filepath.Join(brain, "sess-1", "artifacts_new", "sub", "deep", "img.png"),
		filepath.Join(brain, "sess-1", "task.md"),
		filepath.Join(brain, "sess-1", ".system_generated", "logs", "debug.log"),
		filepath.Join(brain, "sess-1", ".system_generated", "subagents", "readme.txt"),
		filepath.Join(brain, "sess-1", ".system_generated", "browser", "trace.json"),
	}
	for _, f := range ignoredFiles {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("ignored"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for _, p := range append(ignoredDirs, ignoredFiles...) {
		for _, op := range []fsnotify.Op{fsnotify.Create, fsnotify.Write, fsnotify.Remove} {
			if s.onEvent(fsnotify.Event{Name: p, Op: op}) {
				t.Fatalf("onEvent(%q, %v) = true, want false", p, op)
			}
		}
	}

	events, cancel := s.Subscribe()
	defer cancel()

	writeTranscript(t, dir, "sess-2",
		mustJSON(t, map[string]any{
			"source":     "USER_EXPLICIT",
			"type":       "USER_INPUT",
			"created_at": now.Add(time.Second).Format(time.RFC3339),
			"content":    "new session",
		}),
	)

	waitSess2 := time.After(3 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.Kind == core.SessionsChanged && ev.SessionID == "sess-2" {
				goto checkSubagent
			}
		case <-waitSess2:
			t.Fatal("timed out waiting for sess-2 SessionsChanged")
		}
	}

checkSubagent:
	writeSubagentMeta(t, dir, "sess-1", "c1.json", map[string]any{
		"conversationId": "sess-2",
		"subagentDescriptor": map[string]any{
			"typeName": "research",
			"role":     "Explorer",
		},
	})

	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.Kind == core.SessionsChanged {
				if sess, ok := s.Session("sess-1"); ok && len(sess.Subagents) == 1 {
					assertNoIgnoredWatches()
					watches := s.w.WatchList()
					wantLogs := filepath.Join(brain, "sess-2", ".system_generated", "logs")
					wantSub := filepath.Join(brain, "sess-1", ".system_generated", "subagents")
					if !slices.Contains(watches, wantLogs) || !slices.Contains(watches, wantSub) {
						t.Fatalf("WatchList %v missing incremental watches (%q, %q)", watches, wantLogs, wantSub)
					}
					return
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for incremental sess-1 subagent update")
		}
	}
}
