package agy

import "strings"

const (
	geminiContextWindow = 1_048_576
	claudeContextWindow = 200_000
)

type modelWindow struct {
	prefix string
	window int64
}

var modelWindows = []modelWindow{
	{"gemini-4-", geminiContextWindow},
	{"gemini-3-", geminiContextWindow},
	{"gemini-2.5-", geminiContextWindow},
	{"gemini-2.0-", geminiContextWindow},
	{"gemini-1.5-pro", geminiContextWindow},
	{"gemini-1.5-flash", geminiContextWindow},
	{"claude-opus-4", claudeContextWindow},
	{"claude-opus-5", claudeContextWindow},
	{"claude-sonnet-4", claudeContextWindow},
	{"claude-haiku-4", claudeContextWindow},
	{"claude-3-7-", claudeContextWindow},
	{"claude-3-5-", claudeContextWindow},
}

// contextWindow returns the known context-window size in tokens for model,
// or 0 when model is empty or unknown.
func contextWindow(model string) int64 {
	if model == "" {
		return 0
	}
	m := strings.ToLower(strings.TrimSpace(model))
	for _, mw := range modelWindows {
		if strings.HasPrefix(m, mw.prefix) {
			return mw.window
		}
	}
	return 0
}
