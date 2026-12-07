package tui

import (
	"strings"

	"github.com/DanielTso/ccdeck/internal/core"
)

// Conversation rendering shared by the Sessions preview, the Live panes and
// the transcript.

// convoTail renders the end of a conversation in at most n lines of width
// w, newest at the bottom. err is why the entries could not be read.
func convoTail(st styles, entries []core.Entry, err error, w, n int) []string {
	if err != nil {
		return []string{st.err.Render(truncate("Cannot read the conversation: "+oneLine(err.Error()), w))}
	}
	if len(entries) == 0 {
		return []string{st.muted.Render("Nothing said yet.")}
	}
	// Render backwards from the newest entry and stop once n lines are
	// filled, so a long conversation costs only what is shown.
	var blocks [][]string
	total := 0
	comfy := st.typo.Density == "comfortable" && w >= 30 && n >= 8
	for i := len(entries) - 1; i >= 0 && total < n; i-- {
		b := entryLines(st, entries[i], w)
		pairedResult := entries[i].Kind == core.EntryToolResult && i > 0 && entries[i-1].Kind == core.EntryToolUse
		if i > 0 && (entries[i].Kind == core.EntryPrompt || (comfy && !pairedResult)) {
			b = append([]string{""}, b...)
		}
		blocks = append(blocks, b)
		total += len(b)
	}
	lines := make([]string, 0, total)
	for i := len(blocks) - 1; i >= 0; i-- {
		lines = append(lines, blocks[i]...)
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// entryLines renders one entry compactly: prompts and prose wrapped to a
// few lines, everything else on one line.
func entryLines(st styles, e core.Entry, w int) []string {
	g := st.glyphSet()
	switch e.Kind {
	case core.EntryPrompt:
		return textBlock(st.accent.Render(g.prompt+" "), st.bold.Render, e.Text, w, 3)
	case core.EntryText:
		if !st.noMarkdown {
			return markdownBlock(st, "  ", e.Text, w, 4)
		}
		return textBlock("  ", st.text.Render, e.Text, w, 4)
	}
	return []string{entryLine(st, e, w)}
}

// textBlock wraps text to w cells under a two-cell lead, keeping its line
// breaks so tables and code keep their shape, then keeps at most maxLines
// (0 means all) and marks a cut with an ellipsis.
func textBlock(lead string, style func(...string) string, text string, w, maxLines int) []string {
	ls := paragraphs(text, w-2)
	if len(ls) == 0 {
		ls = []string{""}
	}
	styled := make([]string, len(ls))
	for i, l := range ls {
		styled[i] = style(l)
	}
	return capBlock(lead, styled, w, maxLines)
}

func markdownBlock(st styles, lead, text string, w, maxLines int) []string {
	ls := renderMarkdownLines(st, text, w-2)
	if len(ls) == 0 {
		ls = []string{""}
	}
	return capBlock(lead, ls, w, maxLines)
}

func capBlock(lead string, ls []string, w, maxLines int) []string {
	if maxLines > 0 && len(ls) > maxLines {
		ls = ls[:maxLines]
		ls[maxLines-1] = truncate(ls[maxLines-1]+" …", w-2)
	}
	out := make([]string, len(ls))
	for i, l := range ls {
		p := "  "
		if i == 0 {
			p = lead
		}
		out[i] = p + l
	}
	return out
}

// entryLine is the one-line form of an entry.
func entryLine(st styles, e core.Entry, w int) string {
	g := st.glyphSet()
	switch e.Kind {
	case core.EntryPrompt:
		return st.accent.Render(g.prompt+" ") + st.bold.Render(truncate(oneLine(e.Text), w-2))
	case core.EntryText:
		return "  " + st.text.Render(truncate(oneLine(e.Text), w-2))
	case core.EntryThinking:
		t := "thinking"
		if s := oneLine(e.Text); s != "" {
			t += ": " + s
		}
		return "  " + st.muted.Italic(!st.noItalic).Render(truncate(g.thinking+" "+t, w-2))
	case core.EntryToolUse:
		tool := toolName(e)
		return "  " + st.muted.Render(g.tool+" ") + st.text.Render(tool) + " " +
			st.muted.Render(truncate(oneLine(e.Text), w-4-width(tool)-1))
	case core.EntryToolResult:
		return "    " + resultLine(st, e, w-4)
	case core.EntryCommand:
		return st.accent.Render(g.prompt+" ") + st.muted.Render(truncate(oneLine(e.Text), w-2))
	case core.EntryCompact:
		label := " " + oneLine(e.Text) + " "
		return "  " + st.faint.Render(truncate(g.rule+g.rule+label+strings.Repeat(g.rule, max(0, w-6-width(label))), w-2))
	}
	return ""
}

// resultLine is a tool result's first line, marked as a failure or not.
func resultLine(st styles, e core.Entry, w int) string {
	g := st.glyphSet()
	first, _, _ := strings.Cut(strings.TrimSpace(e.Text), "\n")
	if e.IsError {
		return st.err.Render(truncate(g.errMark+" "+oneLine(first), w))
	}
	return st.muted.Render(truncate(g.result+" "+oneLine(first), w))
}

func toolName(e core.Entry) string {
	if t := oneLine(e.Tool); t != "" {
		return t
	}
	return "tool"
}
