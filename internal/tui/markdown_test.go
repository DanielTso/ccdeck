package tui

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/DanielTso/ccdeck/internal/core"
)

func TestRenderMarkdownLinesConstructs(t *testing.T) {
	st := newStyles(builtins[0])

	t.Run("plain text matches paragraphs", func(t *testing.T) {
		txt := "First paragraph with enough words to wrap nicely.\n\nSecond line."
		md := renderMarkdownLines(st, txt, 30)
		plain := paragraphs(txt, 30)
		if len(md) != len(plain) {
			t.Fatalf("len(md)=%d != len(plain)=%d", len(md), len(plain))
		}
		for i := range md {
			if got := ansi.Strip(md[i]); got != plain[i] {
				t.Errorf("line %d: got %q, want %q", i, got, plain[i])
			}
		}
	})

	t.Run("headings strip hashes and style", func(t *testing.T) {
		lines := renderMarkdownLines(st, "# Top Title\n## Sub Heading", 40)
		if len(lines) != 2 {
			t.Fatalf("got %d lines: %q", len(lines), lines)
		}
		if got := ansi.Strip(lines[0]); got != "Top Title" {
			t.Errorf("H1 = %q", got)
		}
		if got := ansi.Strip(lines[1]); got != "Sub Heading" {
			t.Errorf("H2 = %q", got)
		}
	})

	t.Run("fenced code block keeps indentation and gutter", func(t *testing.T) {
		src := "```go\nfunc main() {\n    println(1)\n}\n```"
		lines := renderMarkdownLines(st, src, 40)
		if len(lines) != 4 {
			t.Fatalf("got %d lines: %q", len(lines), lines)
		}
		if got := ansi.Strip(lines[0]); got != "│ go" {
			t.Errorf("lang header = %q, want %q", got, "│ go")
		}
		if got := ansi.Strip(lines[2]); got != "│     println(1)" {
			t.Errorf("indented code = %q, want %q", got, "│     println(1)")
		}
		for i, l := range lines {
			if w := width(l); w > 40 {
				t.Errorf("line %d width %d > 40", i, w)
			}
		}
	})

	t.Run("blockquote, lists, horizontal rule, and inline spans", func(t *testing.T) {
		src := strings.Join([]string{
			"> quoted **bold** and `code`",
			"---",
			"- first bullet item that wraps cleanly across lines",
			"1. numbered item with *italic* text",
		}, "\n")
		lines := renderMarkdownLines(st, src, 32)
		joined := ansi.Strip(strings.Join(lines, "\n"))
		for _, want := range []string{"▎ quoted bold and code", "────────", "• first bullet", "1. numbered item with italic"} {
			if !strings.Contains(joined, want) {
				t.Errorf("missing %q in:\n%s", want, joined)
			}
		}
		for i, l := range lines {
			if w := width(l); w > 32 {
				t.Errorf("line %d width %d > 32: %q", i, w, ansi.Strip(l))
			}
		}
	})

	t.Run("ascii mode emits zero multi-byte runes", func(t *testing.T) {
		ast := newStylesWith(builtins[0], Typography{Glyphs: "ascii"}, Layout{})
		src := "# H\n> q\n---\n- item\n```sh\necho hi\n```"
		for i, l := range renderMarkdownLines(ast, src, 30) {
			plain := ansi.Strip(l)
			if !isPureASCII(plain) {
				t.Errorf("line %d contains non-ASCII: %q", i, plain)
			}
		}
	})

	t.Run("noMarkdown flag preserves literal syntax in convo", func(t *testing.T) {
		noMD := newStylesWith(builtins[0], Typography{NoMarkdown: true}, Layout{})
		lines := entryLines(noMD, core.Entry{Kind: core.EntryText, Text: "# Raw **stay**"}, 40)
		if got := strings.TrimSpace(ansi.Strip(lines[0])); got != "# Raw **stay**" {
			t.Errorf("NoMarkdown rendered %q, want raw syntax", got)
		}
	})
}

func TestExtractMarkdownPathsAndReadMarkdownFile(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "docs")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(dir, "README.md")
	spec := filepath.Join(sub, "SPEC.md")
	absOther := filepath.Join(t.TempDir(), "NOTES.md")
	for p, body := range map[string]string{
		readme:   "# Readme\n",
		spec:     "# Spec\n",
		absOther: "# Notes\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Symlink and FIFO must both be rejected.
	sym := filepath.Join(dir, "LINK.md")
	if err := os.Symlink(readme, sym); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "PIPE.md")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}

	entries := []core.Entry{
		{Kind: core.EntryText, Text: "See README.md and missing.md and " + sym + " and " + fifo},
		{Kind: core.EntryToolUse, Tool: "Read", Text: "docs/SPEC.md"},
		{Kind: core.EntryText, Text: "Updated [notes](file://" + absOther + "#L10-L20) and `README.md`"},
	}

	got := extractMarkdownPaths(entries, dir)
	want := []string{absOther, readme, spec}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	body, err := readMarkdownFile(readme)
	if err != nil || body != "# Readme\n" {
		t.Fatalf("readMarkdownFile(%q) = (%q, %v)", readme, body, err)
	}
	if _, err := readMarkdownFile(sym); err == nil {
		t.Error("readMarkdownFile should reject symlink")
	}
	if _, err := readMarkdownFile(fifo); err == nil {
		t.Error("readMarkdownFile should reject FIFO without hanging")
	}
	if _, err := readMarkdownFile(dir); err == nil {
		t.Error("readMarkdownFile should reject directory")
	}

	big := filepath.Join(dir, "BIG.md")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxMarkdownBytes + 1); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := readMarkdownFile(big); err == nil {
		t.Error("readMarkdownFile should reject file exceeding 2 MiB")
	}
}

func TestExtractMarkdownPathsConfinement(t *testing.T) {
	outside := t.TempDir()
	outsideDoc := filepath.Join(outside, "SECRET.md")
	if err := os.WriteFile(outsideDoc, []byte("# Secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	insideDir := filepath.Join(proj, "docs")
	if err := os.MkdirAll(insideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	insideDoc := filepath.Join(insideDir, "GUIDE.md")
	if err := os.WriteFile(insideDoc, []byte("# Guide\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	linkDir := filepath.Join(proj, "linkdir")
	if err := os.Symlink(outside, linkDir); err != nil {
		t.Fatal(err)
	}

	relOutside, err := filepath.Rel(proj, outsideDoc)
	if err != nil {
		t.Fatal(err)
	}

	entries := []core.Entry{
		{Kind: core.EntryText, Text: "Bad relative: " + relOutside + " and file://" + relOutside},
		{Kind: core.EntryText, Text: "Bad symlink dir: linkdir/SECRET.md and file://linkdir/SECRET.md"},
		{Kind: core.EntryText, Text: "Good relative: docs/GUIDE.md and good abs: " + outsideDoc},
	}

	got := extractMarkdownPaths(entries, proj)
	want := []string{insideDoc, outsideDoc}
	if len(got) != len(want) {
		t.Fatalf("extractMarkdownPaths = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
