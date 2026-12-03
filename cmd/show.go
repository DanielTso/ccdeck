package cmd

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/DanielTso/ccdeck/internal/claude"
	"github.com/DanielTso/ccdeck/internal/core"
)

func newShowCmd() *cobra.Command {
	var asJSON, asMarkdown bool
	var limit int
	c := &cobra.Command{
		Use:   "show <id>",
		Short: "Show one session's summary and recent conversation",
		Long:  "Show one session's summary and recent conversation. The id may be\nabbreviated to any prefix that matches only one session.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if asJSON && asMarkdown {
				return errors.New("--json and --markdown cannot be used together")
			}
			s := settingsOf(cmd)
			cfg, err := loadConfig(s)
			if err != nil {
				return err
			}
			st, err := openStore(s, cfg.Config, nil, false)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }() // read-only; Close only saves the cache
			if err := waitReady(cmd.Context(), st); err != nil {
				return err
			}
			sess, err := findSession(st.Sessions(), args[0])
			if err != nil {
				return err
			}
			entries, err := st.Entries(sess.ID, limit)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), struct {
					Session core.Session `json:"session"`
					Entries []core.Entry `json:"entries"`
				}{sess, entries})
			}
			if asMarkdown {
				return writeShowMarkdown(cmd.OutOrStdout(), sess, entries, time.Now())
			}
			return writeShow(cmd.OutOrStdout(), sess, entries, time.Now())
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the session and entries as JSON")
	c.Flags().BoolVar(&asMarkdown, "markdown", false, "print the session and entries as Markdown")
	c.Flags().IntVarP(&limit, "entries", "n", 20, "recent conversation entries to show; 0 for all")
	return c
}

// findSession finds the one session whose id starts with prefix.
func findSession(sessions []core.Session, prefix string) (core.Session, error) {
	if prefix == "" {
		return core.Session{}, errors.New("empty session id")
	}
	var found []core.Session
	for _, s := range sessions {
		if s.ID == prefix {
			return s, nil
		}
		if strings.HasPrefix(s.ID, prefix) {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 0:
		return core.Session{}, fmt.Errorf("no session id starts with %q; ccdeck list shows them", prefix)
	case 1:
		return found[0], nil
	}
	ids := make([]string, len(found))
	for i, s := range found {
		ids[i] = clean(s.ID)
	}
	return core.Session{}, fmt.Errorf("%q matches %d sessions: %s", prefix, len(found), strings.Join(ids, ", "))
}

func writeShow(w io.Writer, s core.Session, entries []core.Entry, now time.Time) error {
	row := func(k, v string) { _, _ = fmt.Fprintf(w, "%-10s %s\n", k, v) }
	row("session", clean(s.ID))
	if s.Source != "" {
		row("source", clean(s.Source))
	}
	row("title", clean(s.Title))
	row("status", status(s))
	if s.Live != nil {
		row("process", fmt.Sprintf("pid %d %s, %s since %s", s.Live.PID, clean(s.Live.Name), s.Live.Status, age(s.Live.StatusSince, now)))
	}
	row("project", orDash(cleanPath(s.ProjectDir)))
	row("branch", orDash(s.GitBranch))
	row("model", orDash(s.Model))
	row("started", stamp(s.StartedAt))
	row("active", stamp(s.LastActivity)+" ("+age(s.LastActivity, now)+")")
	row("activity", fmt.Sprintf("%d turns, %d messages, %d tool calls", s.Turns, s.Messages, s.ToolCalls))
	row("context", contextLong(s))
	row("cost", costLong(s.CostUSD, s.CostKind))
	if m := s.Meter; m != nil {
		row("meter", meterSummary(*m, now))
	}
	for _, model := range slices.Sorted(maps.Keys(s.Usage)) {
		u := s.Usage[model]
		row("tokens", fmt.Sprintf("%s: %s total, %s fresh (in %s, out %s, cache read %s, write %s)",
			orDash(claude.DescribeUsageKey(model)), tokens(u.Total()), tokens(u.Fresh()), tokens(u.Input), tokens(u.Output),
			tokens(u.CacheRead), tokens(u.CacheWrite5m+u.CacheWrite1h)))
	}
	for _, a := range s.Subagents {
		row("subagent", fmt.Sprintf("%s %s: %s (%s tokens)", shortID(a.ID), orDash(a.Type), clip(clean(a.Description), 60), tokens(a.Usage.Total())))
	}
	if len(entries) == 0 {
		return nil
	}
	_, _ = fmt.Fprintln(w)
	for _, e := range entries {
		_, _ = fmt.Fprintln(w, entryLine(e, s.Source))
	}
	return nil
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// entryLine is one conversation entry on one line.
func entryLine(e core.Entry, source string) string {
	var tag string
	switch e.Kind {
	case core.EntryPrompt:
		tag = "you"
	case core.EntryText:
		tag = "claude"
		if source == "agy" {
			tag = "agy"
		}
	case core.EntryThinking:
		tag = "thinking"
	case core.EntryToolUse:
		tag = "▸ " + clean(e.Tool)
	case core.EntryToolResult:
		tag = "  ↳"
		if e.IsError {
			tag = "  ✗"
		}
	case core.EntryCommand:
		tag = "command"
	case core.EntryCompact:
		tag = "compacted"
	default:
		tag = clean(string(e.Kind))
	}
	t := "     "
	if !e.Time.IsZero() {
		t = e.Time.Local().Format("15:04")
	}
	return clip(t+" "+tag+"  "+clean(e.Text), 160)
}

// contextLong describes the context for show: "-" when it is unknown (no
// reply yet, or a compaction since the last one).
func contextLong(s core.Session) string {
	if s.ContextTokens <= 0 {
		return "-"
	}
	ctx := tokens(s.ContextTokens)
	if p, ok := s.ContextPercent(); ok {
		return fmt.Sprintf("%s of %s (%.0f%%)", ctx, tokens(s.ContextWindow), p)
	}
	return ctx + " (window unknown)"
}

type errWriter struct {
	w   io.Writer
	err error
}

func (ew *errWriter) printf(format string, args ...any) {
	if ew.err != nil {
		return
	}
	_, ew.err = fmt.Fprintf(ew.w, format, args...)
}

func writeShowMarkdown(w io.Writer, s core.Session, entries []core.Entry, now time.Time) error {
	ew := errWriter{w: w}
	title := clean(s.Title)
	if title == "" {
		title = clean(s.ID)
	}
	ew.printf("# %s\n\n", title)

	ew.printf("- **Session:** `%s`\n", clean(s.ID))
	if s.Source != "" {
		ew.printf("- **Source:** %s\n", clean(s.Source))
	}
	ew.printf("- **Status:** %s\n", status(s))
	if s.Live != nil {
		ew.printf("- **Process:** pid %d %s, %s since %s\n", s.Live.PID, clean(s.Live.Name), s.Live.Status, age(s.Live.StatusSince, now))
	}
	ew.printf("- **Project:** %s\n", orDash(cleanPath(s.ProjectDir)))
	ew.printf("- **Branch:** %s\n", orDash(s.GitBranch))
	ew.printf("- **Model:** %s\n", orDash(s.Model))
	ew.printf("- **Started:** %s\n", stamp(s.StartedAt))
	ew.printf("- **Last Active:** %s (%s)\n", stamp(s.LastActivity), age(s.LastActivity, now))
	ew.printf("- **Activity:** %d turns, %d messages, %d tool calls\n", s.Turns, s.Messages, s.ToolCalls)
	ew.printf("- **Context:** %s\n", contextLong(s))
	ew.printf("- **Cost:** %s\n", costLong(s.CostUSD, s.CostKind))
	if m := s.Meter; m != nil {
		ew.printf("- **Meter:** %s\n", meterSummary(*m, now))
	}

	if len(s.Usage) > 0 {
		ew.printf("\n## Token Usage\n\n")
		ew.printf("| Model | Total | Fresh | Input | Output | Cache Read | Cache Write |\n")
		ew.printf("| --- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
		for _, model := range slices.Sorted(maps.Keys(s.Usage)) {
			u := s.Usage[model]
			label := strings.ReplaceAll(orDash(claude.DescribeUsageKey(model)), "|", "\\|")
			ew.printf("| %s | %s | %s | %s | %s | %s | %s |\n",
				label, tokens(u.Total()), tokens(u.Fresh()), tokens(u.Input), tokens(u.Output),
				tokens(u.CacheRead), tokens(u.CacheWrite5m+u.CacheWrite1h))
		}
	}

	if len(s.Subagents) > 0 {
		ew.printf("\n## Subagents\n\n")
		for _, a := range s.Subagents {
			ew.printf("- **%s** (`%s`): %s — %s tokens\n",
				shortID(a.ID), orDash(a.Type), orDash(clean(a.Description)), tokens(a.Usage.Total()))
		}
	}

	if len(entries) > 0 {
		ew.printf("\n## Conversation\n")
		for _, e := range entries {
			writeMarkdownEntry(&ew, e)
		}
	}
	return ew.err
}

func writeMarkdownEntry(ew *errWriter, e core.Entry) {
	ts := ""
	if !e.Time.IsZero() {
		ts = " (" + e.Time.Local().Format("15:04") + ")"
	}
	text := cleanMultiline(e.Text)

	switch e.Kind {
	case core.EntryPrompt:
		ew.printf("\n### You%s\n", ts)
		writeMarkdownBody(ew, text)
	case core.EntryText:
		ew.printf("\n### Assistant%s\n", ts)
		writeMarkdownBody(ew, text)
	case core.EntryThinking:
		writeMarkdownThinking(ew, ts, text)
	case core.EntryToolUse:
		ew.printf("\n**Tool: %s**%s\n", orDash(e.Tool), ts)
		writeFencedText(ew, text)
	case core.EntryToolResult:
		label := "Tool Result"
		if e.IsError {
			label = "Tool Result (error)"
		}
		ew.printf("\n**%s**%s\n", label, ts)
		writeFencedText(ew, text)
	case core.EntryCommand:
		ew.printf("\n### Command%s\n", ts)
		writeMarkdownBody(ew, text)
	case core.EntryCompact:
		ew.printf("\n*Conversation compacted%s*\n", ts)
		writeMarkdownBody(ew, text)
	default:
		ew.printf("\n### %s%s\n", orDash(string(e.Kind)), ts)
		writeMarkdownBody(ew, text)
	}
}

func writeMarkdownBody(ew *errWriter, text string) {
	if text != "" {
		ew.printf("\n%s\n", text)
	}
}

func writeMarkdownThinking(ew *errWriter, ts, text string) {
	if text == "" {
		ew.printf("\n> *Thinking*%s\n", ts)
		return
	}
	prefix := "*Thinking:*"
	if ts != "" {
		prefix += ts
	}
	lines := strings.Split(text, "\n")
	ew.printf("\n> %s %s\n", prefix, lines[0])
	for _, line := range lines[1:] {
		if line == "" {
			ew.printf(">\n")
		} else {
			ew.printf("> %s\n", line)
		}
	}
}

func writeFencedText(ew *errWriter, text string) {
	if text == "" {
		return
	}
	fence := markdownFence(text)
	ew.printf("\n%stext\n%s\n%s\n", fence, text, fence)
}

// markdownFence returns a backtick fence longer than any backtick run in text.
func markdownFence(text string) string {
	maxRun, run := 0, 0
	for i := 0; i < len(text); i++ {
		if text[i] == '`' {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 0
		}
	}
	n := max(3, maxRun+1)
	return strings.Repeat("`", n)
}

// cleanMultiline strips terminal escape sequences and unsafe control
// characters while keeping newlines and tabs intact for Markdown blocks.
func cleanMultiline(s string) string {
	s = strings.ReplaceAll(ansi.Strip(s), "\r\n", "\n")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}
