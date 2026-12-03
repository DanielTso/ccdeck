package tui

import (
	"fmt"
	"math"

	"charm.land/lipgloss/v2"

	"github.com/DanielTso/ccdeck/internal/core"
)

// glyphSet holds the UI symbols for one glyph mode ("unicode", "nerd", "ascii").
type glyphSet struct {
	busy     string
	idle     string
	waiting  string
	ended    string
	unknown  string
	tool     string
	result   string
	errMark  string
	thinking string
	branch   string
	folder   string
	pin      string
	closeTab string
	cpu      string
	ram      string
	burn     string
	ellipsis string
	prompt   string
	rule     string
	gutter   string
	quote    string
	bullet   string
}

var glyphsUnicode = glyphSet{
	busy:     "●",
	idle:     "○",
	waiting:  "◆",
	ended:    "·",
	unknown:  "?",
	tool:     "▸",
	result:   "↳",
	errMark:  "✗",
	thinking: "∴",
	branch:   "⎇",
	folder:   "▤",
	pin:      "•",
	closeTab: "×",
	cpu:      "CPU",
	ram:      "RAM",
	burn:     "Δ",
	ellipsis: "…",
	prompt:   "›",
	rule:     "─",
	gutter:   "│",
	quote:    "▎",
	bullet:   "•",
}

var glyphsNerd = glyphSet{
	busy:     "\uf111",
	idle:     "\uf10c",
	waiting:  "\uf071",
	ended:    "\uf192",
	unknown:  "\uf059",
	tool:     "\uf0da",
	result:   "\uf178",
	errMark:  "\uf00d",
	thinking: "\uf0eb",
	branch:   "\ue0a0",
	folder:   "\uf07b",
	pin:      "\uf08d",
	closeTab: "×",
	cpu:      "\uf4bc",
	ram:      "\uf2db",
	burn:     "\uf0e7",
	ellipsis: "…",
	prompt:   "\uf105",
	rule:     "─",
	gutter:   "│",
	quote:    "▎",
	bullet:   "•",
}

var glyphsASCII = glyphSet{
	busy:     "*",
	idle:     "o",
	waiting:  "!",
	ended:    ".",
	unknown:  "?",
	tool:     ">",
	result:   "->",
	errMark:  "x",
	thinking: "~",
	branch:   "@",
	folder:   "/",
	pin:      "*",
	closeTab: "x",
	cpu:      "CPU",
	ram:      "RAM",
	burn:     "tok/m",
	ellipsis: "...",
	prompt:   ">",
	rule:     "-",
	gutter:   "|",
	quote:    "|",
	bullet:   "-",
}

func resolveGlyphs(mode string) glyphSet {
	switch mode {
	case "nerd":
		return glyphsNerd
	case "ascii":
		return glyphsASCII
	default:
		return glyphsUnicode
	}
}

func (g glyphSet) status(s core.Status) string {
	switch s {
	case core.StatusBusy:
		return g.busy
	case core.StatusIdle:
		return g.idle
	case core.StatusWaiting:
		return g.waiting
	case core.StatusEnded:
		return g.ended
	default:
		return g.unknown
	}
}

// border is a box-drawing set. The shape carries meaning on its own, so
// focus and waiting do not depend on colour: heavy for the focused pane,
// double for a session waiting on the user.
type border struct{ tl, tr, bl, br, h, v string }

var (
	borderRound   = border{"╭", "╮", "╰", "╯", "─", "│"}
	borderHeavy   = border{"┏", "┓", "┗", "┛", "━", "┃"}
	borderDouble  = border{"╔", "╗", "╚", "╝", "═", "║"}
	borderSharp   = border{"┌", "┐", "└", "┘", "─", "│"}
	borderThick   = borderHeavy
	borderMinimal = border{" ", " ", " ", " ", "─", " "}

	borderASCII        = border{"+", "+", "+", "+", "-", "|"}
	borderASCIIHeavy   = border{"#", "#", "#", "#", "#", "#"}
	borderASCIIDouble  = border{"=", "=", "=", "=", "=", "="}
	borderASCIIMinimal = border{" ", " ", " ", " ", "-", " "}
)

func resolveBorders(typo Typography) (normal, focused, waiting border) {
	if typo.Glyphs == "ascii" {
		focused = borderASCIIHeavy
		waiting = borderASCIIDouble
		switch typo.Borders {
		case "thick":
			normal = borderASCIIHeavy
		case "minimal":
			normal = borderASCIIMinimal
		default:
			normal = borderASCII
		}
		return normal, focused, waiting
	}
	focused = borderHeavy
	waiting = borderDouble
	switch typo.Borders {
	case "sharp":
		normal = borderSharp
	case "thick":
		normal = borderThick
	case "minimal":
		normal = borderMinimal
	default:
		normal = borderRound
	}
	return normal, focused, waiting
}

func (b border) lipgloss() lipgloss.Border {
	return lipgloss.Border{
		Top:         b.h,
		Bottom:      b.h,
		Left:        b.v,
		Right:       b.v,
		TopLeft:     b.tl,
		TopRight:    b.tr,
		BottomLeft:  b.bl,
		BottomRight: b.br,
	}
}

// formatCPU formats a CPU percentage in a fixed 5-character tabular width
// for normal values (0.0% to 999%).
func formatCPU(pct float64) string {
	if math.IsNaN(pct) || math.IsInf(pct, 0) || pct < 0 {
		pct = 0
	}
	if pct >= 100 {
		return fmt.Sprintf("%4.0f%%", pct)
	}
	return fmt.Sprintf("%4.1f%%", pct)
}

// formatBytesMB formats resident memory rss (in bytes) into a fixed
// 5-character tabular width using MiB or GiB units.
func formatBytesMB(rss int64) string {
	if rss <= 0 {
		return "   0M"
	}
	mb := float64(rss) / (1024 * 1024)
	if mb < 10 {
		return fmt.Sprintf("%4.1fM", mb)
	}
	if mb < 1000 {
		return fmt.Sprintf("%4.0fM", mb)
	}
	gb := float64(rss) / (1024 * 1024 * 1024)
	if gb < 100 {
		return fmt.Sprintf("%4.1fG", gb)
	}
	return fmt.Sprintf("%4.0fG", gb)
}

// formatBurnRate formats a fresh-token burn rate (tokens per minute) in a
// stable 7-character tabular width.
func formatBurnRate(tokPerMin int64) string {
	if tokPerMin < 0 {
		tokPerMin = 0
	}
	return fmt.Sprintf("%5s/m", fmtTokens(tokPerMin))
}
