package agy

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	titleMaxRunes      = 120
	toolSummaryRunes   = 200
	toolResultMaxRunes = 2000
)

type wireToolCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

type wireLine struct {
	StepIndex       int            `json:"step_index"`
	Source          string         `json:"source"`
	Type            string         `json:"type"`
	Status          string         `json:"status"`
	CreatedAt       string         `json:"created_at"`
	Model           string         `json:"model"`
	InputTokens     int64          `json:"input_tokens"`
	CacheReadTokens int64          `json:"cache_read_tokens"`
	OutputTokens    int64          `json:"output_tokens"`
	Thinking        string         `json:"thinking"`
	Content         string         `json:"content"`
	Error           string         `json:"error"`
	ToolCalls       []wireToolCall `json:"tool_calls"`
}

func decodeLine(line []byte) (wireLine, bool) {
	var l wireLine
	if err := decodeTolerant(line, &l); err != nil {
		return wireLine{}, false
	}
	return l, true
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func between(s, openTag, closeTag string) (string, bool) {
	i := strings.Index(s, openTag)
	if i < 0 {
		return "", false
	}
	rest := s[i+len(openTag):]
	j := strings.Index(rest, closeTag)
	if j < 0 {
		return "", false
	}
	return rest[:j], true
}

func extractPrompt(source, content string) string {
	if inner, ok := between(content, "<USER_REQUEST>", "</USER_REQUEST>"); ok {
		return strings.TrimSpace(inner)
	}
	if source != "USER_EXPLICIT" {
		return ""
	}
	lines := strings.Split(content, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if isContextSummaryOnlyLine(line) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func isContextSummaryOnlyLine(line string) bool {
	t := strings.TrimSpace(line)
	if t == "<CONTEXT_SUMMARY>" || t == "</CONTEXT_SUMMARY>" || t == "<CONTEXT_SUMMARY/>" {
		return true
	}
	return strings.HasPrefix(t, "<CONTEXT_SUMMARY>") && strings.HasSuffix(t, "</CONTEXT_SUMMARY>")
}

func oneLine(s string, maxRunes int) string {
	collapsed := strings.Join(strings.Fields(s), " ")
	if maxRunes > 0 {
		return clipRunes(collapsed, maxRunes)
	}
	return collapsed
}

func clipRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes-1 {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

var summaryArgKeys = []string{
	"CommandLine",
	"command",
	"Path",
	"path",
	"query",
	"Prompt",
	"Description",
	"Url",
	"Action",
}

func toolArgSummary(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	for _, key := range summaryArgKeys {
		if v, ok := args[key].(string); ok && strings.TrimSpace(v) != "" {
			return oneLine(v, toolSummaryRunes)
		}
	}
	b, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return oneLine(string(b), toolSummaryRunes)
}

func toolCallPath(tc wireToolCall) string {
	switch tc.Name {
	case "read_file", "write_file", "edit_file":
	default:
		return ""
	}
	for _, k := range []string{"Path", "path"} {
		if p, ok := tc.Args[k].(string); ok && filepath.IsAbs(p) {
			return filepath.Dir(filepath.Clean(p))
		}
	}
	return ""
}
