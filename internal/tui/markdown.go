package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/DanielTso/ccdeck/internal/core"
)

const maxMarkdownBytes = 2 << 20 // 2 MiB

// renderMarkdownLines renders Markdown text into ANSI-styled lines wrapped to
// at most w terminal cells. Plain text with no Markdown tokens produces the
// same line breaks and visible content as paragraphs(text, w).
func renderMarkdownLines(st styles, text string, w int) []string {
	if w <= 0 {
		return nil
	}
	clean := strings.TrimSpace(sanitize(text))
	if clean == "" {
		return nil
	}
	g := st.glyphSet()
	rawLines := strings.Split(clean, "\n")

	var out []string
	inFence := false
	fenceTicks := 0
	blank := false

	for _, raw := range rawLines {
		l := strings.TrimRight(strings.ReplaceAll(raw, "\t", "    "), " ")
		trimmed := strings.TrimSpace(l)

		if inFence {
			if ticks := countLeading(trimmed, '`'); ticks >= fenceTicks && strings.TrimSpace(trimmed[ticks:]) == "" {
				inFence = false
				fenceTicks = 0
				continue
			}
			gutter := st.faint.Render(g.gutter + " ")
			codeW := max(w-2, 1)
			if l == "" {
				out = append(out, gutter)
				continue
			}
			for _, wl := range wrap(l, codeW) {
				out = append(out, gutter+st.text.Render(wl))
			}
			continue
		}

		if ticks := countLeading(trimmed, '`'); ticks >= 3 {
			lang := strings.TrimSpace(trimmed[ticks:])
			if !strings.Contains(lang, "`") {
				inFence = true
				fenceTicks = ticks
				blank = false
				if lang != "" {
					gutter := st.faint.Render(g.gutter + " ")
					out = append(out, gutter+st.muted.Render(truncate(lang, max(w-2, 1))))
				}
				continue
			}
		}

		if l == "" {
			if !blank && len(out) > 0 {
				out = append(out, "")
			}
			blank = true
			continue
		}
		blank = false

		if isHorizontalRule(trimmed) {
			out = append(out, st.faint.Render(strings.Repeat(g.rule, w)))
			continue
		}

		if level, body, ok := parseHeading(l); ok {
			headStyle := st.bold
			if level == 1 {
				headStyle = st.accent.Bold(true)
			}
			for _, wl := range wrap(body, w) {
				out = append(out, headStyle.Render(wl))
			}
			continue
		}

		if body, ok := parseBlockquote(l); ok {
			prefix := st.faint.Render(g.quote + " ")
			quoteStyle := st.muted.Italic(!st.noItalic)
			bodyW := max(w-2, 1)
			for _, line := range renderInlineWrapped(st, quoteStyle, body, bodyW) {
				out = append(out, prefix+line)
			}
			continue
		}

		if indent, body, ok := parseBullet(l); ok {
			prefix := indent + st.accent.Render(g.bullet+" ")
			cont := indent + "  "
			bodyW := max(w-len(indent)-2, 1)
			wrapped := renderInlineWrapped(st, st.text, body, bodyW)
			for i, line := range wrapped {
				if i == 0 {
					out = append(out, prefix+line)
				} else {
					out = append(out, cont+line)
				}
			}
			continue
		}

		if indent, num, body, ok := parseOrdered(l); ok {
			numPrefix := num + ". "
			prefix := indent + st.accent.Render(numPrefix)
			cont := indent + strings.Repeat(" ", len(numPrefix))
			bodyW := max(w-len(indent)-len(numPrefix), 1)
			wrapped := renderInlineWrapped(st, st.text, body, bodyW)
			for i, line := range wrapped {
				if i == 0 {
					out = append(out, prefix+line)
				} else {
					out = append(out, cont+line)
				}
			}
			continue
		}

		out = append(out, renderInlineWrapped(st, st.text, l, w)...)
	}
	return out
}

func countLeading(s string, b byte) int {
	n := 0
	for n < len(s) && s[n] == b {
		n++
	}
	return n
}

func isHorizontalRule(s string) bool {
	if len(s) < 3 {
		return false
	}
	var marker rune
	count := 0
	for _, r := range s {
		if r == ' ' {
			continue
		}
		if r != '-' && r != '*' && r != '_' {
			return false
		}
		if marker == 0 {
			marker = r
		} else if r != marker {
			return false
		}
		count++
	}
	return count >= 3
}

func parseHeading(l string) (int, string, bool) {
	trimmed := strings.TrimLeft(l, " ")
	level := countLeading(trimmed, '#')
	if level < 1 || level > 6 || len(trimmed) <= level || trimmed[level] != ' ' {
		return 0, "", false
	}
	body := strings.TrimSpace(trimmed[level+1:])
	return level, body, true
}

func parseBlockquote(l string) (string, bool) {
	trimmed := strings.TrimLeft(l, " ")
	if len(l)-len(trimmed) > 3 {
		return "", false
	}
	rest, ok := strings.CutPrefix(trimmed, ">")
	if !ok {
		return "", false
	}
	rest = strings.TrimPrefix(rest, " ")
	return rest, true
}

func parseBullet(l string) (string, string, bool) {
	spaces := countLeading(l, ' ')
	if spaces > 4 {
		return "", "", false
	}
	rest := l[spaces:]
	if strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "* ") {
		return l[:spaces], rest[2:], true
	}
	return "", "", false
}

func parseOrdered(l string) (string, string, string, bool) {
	spaces := countLeading(l, ' ')
	if spaces > 4 {
		return "", "", "", false
	}
	rest := l[spaces:]
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(rest) || rest[i] != '.' || rest[i+1] != ' ' {
		return "", "", "", false
	}
	return l[:spaces], rest[:i], rest[i+2:], true
}

type spanKind uint8

const (
	spanPlain spanKind = iota
	spanBold
	spanItalic
	spanCode
)

type inlineSpan struct {
	text string
	kind spanKind
}

func parseInlineSpans(s string) []inlineSpan {
	if !strings.ContainsAny(s, "*`") {
		return []inlineSpan{{text: s, kind: spanPlain}}
	}
	var spans []inlineSpan
	var plain strings.Builder
	flushPlain := func() {
		if plain.Len() > 0 {
			spans = append(spans, inlineSpan{text: plain.String(), kind: spanPlain})
			plain.Reset()
		}
	}

	for i := 0; i < len(s); {
		switch s[i] {
		case '`':
			end := strings.IndexByte(s[i+1:], '`')
			if end > 0 {
				flushPlain()
				spans = append(spans, inlineSpan{text: s[i+1 : i+1+end], kind: spanCode})
				i += end + 2
				continue
			}
		case '*':
			if i+1 < len(s) && s[i+1] == '*' {
				if end := strings.Index(s[i+2:], "**"); end > 0 {
					flushPlain()
					spans = append(spans, inlineSpan{text: s[i+2 : i+2+end], kind: spanBold})
					i += end + 4
					continue
				}
			} else if end := strings.IndexByte(s[i+1:], '*'); end > 0 {
				flushPlain()
				spans = append(spans, inlineSpan{text: s[i+1 : i+1+end], kind: spanItalic})
				i += end + 2
				continue
			}
		}
		plain.WriteByte(s[i])
		i++
	}
	flushPlain()
	if len(spans) == 0 {
		return []inlineSpan{{text: "", kind: spanPlain}}
	}
	return spans
}

func renderInlineWrapped(st styles, base lipgloss.Style, s string, w int) []string {
	if w <= 0 {
		return nil
	}
	spans := parseInlineSpans(s)
	if len(spans) == 1 && spans[0].kind == spanPlain {
		wrapped := wrap(spans[0].text, w)
		out := make([]string, len(wrapped))
		for i, wl := range wrapped {
			out[i] = base.Render(wl)
		}
		return out
	}

	type token struct {
		text  string
		kind  spanKind
		space bool
	}
	var tokens []token
	for _, sp := range spans {
		for j := 0; j < len(sp.text); {
			isSpace := sp.text[j] == ' '
			k := j + 1
			for k < len(sp.text) && (sp.text[k] == ' ') == isSpace {
				k++
			}
			tokens = append(tokens, token{text: sp.text[j:k], kind: sp.kind, space: isSpace})
			j = k
		}
	}

	var lines []string
	var cur []inlineSpan
	curW := 0

	flush := func() {
		// Drop trailing whitespace on wrapped lines so lines stay within w.
		for len(cur) > 0 && strings.TrimSpace(cur[len(cur)-1].text) == "" {
			cur = cur[:len(cur)-1]
		}
		lines = append(lines, renderSpanSlice(st, base, cur))
		cur = nil
		curW = 0
	}

	pushSpan := func(text string, kind spanKind) {
		if len(cur) > 0 && cur[len(cur)-1].kind == kind {
			cur[len(cur)-1].text += text
		} else {
			cur = append(cur, inlineSpan{text: text, kind: kind})
		}
		curW += width(text)
	}

	for _, tok := range tokens {
		tw := width(tok.text)
		if tok.space {
			if curW == 0 {
				continue
			}
			if curW+tw <= w {
				pushSpan(tok.text, tok.kind)
			} else {
				flush()
			}
			continue
		}

		if curW > 0 && curW+tw > w {
			flush()
		}
		if tw > w {
			chunks := wrap(tok.text, w)
			for ci, ch := range chunks {
				if ci > 0 {
					flush()
				}
				pushSpan(ch, tok.kind)
			}
			continue
		}
		pushSpan(tok.text, tok.kind)
	}
	if len(cur) > 0 || len(lines) == 0 {
		flush()
	}
	return lines
}

func renderSpanSlice(st styles, base lipgloss.Style, spans []inlineSpan) string {
	var b strings.Builder
	for _, sp := range spans {
		switch sp.kind {
		case spanBold:
			b.WriteString(st.bold.Render(sp.text))
		case spanItalic:
			b.WriteString(base.Italic(!st.noItalic).Render(sp.text))
		case spanCode:
			b.WriteString(st.accent.Render(sp.text))
		default:
			b.WriteString(base.Render(sp.text))
		}
	}
	return b.String()
}

var mdPathRe = regexp.MustCompile(`(?:file://)?[A-Za-z0-9_./+-]+\.md(?:\b|$)`)

// extractMarkdownPaths finds existing regular .md file paths referenced in
// entries, deduplicated and ordered most-recent-first.
func extractMarkdownPaths(entries []core.Entry, projectDir string) []string {
	seen := make(map[string]bool)
	var out []string

	var (
		evalProjectDir     string
		evalProjectChecked bool
		evalProjectOK      bool
	)

	for i := len(entries) - 1; i >= 0; i-- {
		text := entries[i].Text
		if text == "" {
			continue
		}
		for _, loc := range mdPathRe.FindAllStringIndex(text, -1) {
			raw := text[loc[0]:loc[1]]
			if loc[0] >= 3 && text[loc[0]-3:loc[0]] == "://" {
				continue
			}
			if loc[0] > 0 && !strings.HasPrefix(raw, "file://") && !strings.HasPrefix(raw, "/") {
				r, _ := utf8.DecodeLastRuneInString(text[:loc[0]])
				if !isPathBoundary(r) {
					continue
				}
			}
			p := strings.TrimPrefix(raw, "file://")
			isRel := !filepath.IsAbs(p)
			if isRel {
				if projectDir == "" {
					continue
				}
				p = filepath.Join(projectDir, p)
			}
			p = filepath.Clean(p)
			if seen[p] {
				continue
			}
			info, err := os.Lstat(p)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if isRel {
				if !evalProjectChecked {
					evalProjectChecked = true
					resolved, err := filepath.EvalSymlinks(projectDir)
					if err == nil {
						evalProjectDir = resolved
						evalProjectOK = true
					}
				}
				if !evalProjectOK {
					continue
				}
				evalTarget, err := filepath.EvalSymlinks(p)
				if err != nil {
					continue
				}
				rel, err := filepath.Rel(evalProjectDir, evalTarget)
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
					continue
				}
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func isPathBoundary(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("([\"'`<:,;=", r)
}

// readMarkdownFile reads a regular .md file up to maxMarkdownBytes (2 MiB),
// rejecting symlinks, FIFOs, directories, and special files via pre- and
// post-open regular-file checks.
func readMarkdownFile(path string) (string, error) {
	if path == "" {
		return "", errors.New("tui: empty markdown file path")
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !linfo.Mode().IsRegular() {
		return "", fmt.Errorf("tui: %s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	finfo, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return "", fmt.Errorf("tui: %s is not a regular file", path)
	}
	if finfo.Size() > maxMarkdownBytes {
		return "", fmt.Errorf("tui: %s exceeds %d bytes", path, maxMarkdownBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxMarkdownBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxMarkdownBytes {
		return "", fmt.Errorf("tui: %s exceeds %d bytes", path, maxMarkdownBytes)
	}
	return string(data), nil
}
