package tui

import (
	"fmt"
	"math"
	"runtime"
	"strings"
	"time"

	"github.com/DanielTso/ccdeck/internal/core"
)

func coreStatusBusyOrIdle(liveCount int) core.Status {
	if liveCount > 0 {
		return core.StatusBusy
	}
	return core.StatusEnded
}

// renderStatusBar builds the single-line live resource status strip shown
// above the footer when StatusLine.Enabled is true. It degrades gracefully
// on narrow terminals so it never wraps or overflows m.width.
func (m *Model) renderStatusBar() string {
	if !m.statusLine.Enabled || m.width <= 0 {
		return ""
	}
	st := m.env.st
	g := st.glyphSet()
	now := m.env.now()

	var (
		liveCount int
		procs     int
		cpu       float64
		rss       int64
		burn      int64
		maxCtx    float64
		hasCtx    bool
	)
	seenPID := map[int]bool{}
	for _, s := range m.env.sessions {
		if s.Live != nil {
			liveCount++
			if s.Live.Resources != nil {
				pid := s.Live.PID
				if pid <= 0 || !seenPID[pid] {
					if pid > 0 {
						seenPID[pid] = true
					}
					procs += s.Live.Resources.ProcCount
					cpu += s.Live.Resources.CPUPercent
					rss += s.Live.Resources.RSSBytes
				}
			}
			if pct, ok := s.ContextPercent(); ok && (!hasCtx || pct > maxCtx) {
				maxCtx, hasCtx = pct, true
			}
		}
		burn += s.BurnRate(now, 5*time.Minute)
	}

	barSt := st.on(st.selected)
	sep := barSt.faint.Render(" · ")

	liveSeg := barSt.statusStyle(coreStatusBusyOrIdle(liveCount)).Render(g.busy + " " + itoa(liveCount) + " live")
	if m.statusLine.ShowResources && procs > 0 {
		liveSeg += barSt.muted.Render(" (" + itoa(procs) + plural(procs, " proc", " procs") + ")")
	}
	cpuSeg := barSt.text.Render(g.cpu + " " + strings.TrimSpace(formatCPU(cpu)))
	ramSeg := barSt.text.Render(g.ram + " " + strings.TrimSpace(formatBytesMB(rss)))
	burnSeg := barSt.text.Render(g.burn + " " + strings.TrimSpace(formatBurnRate(burn)))
	ctxSeg := ""
	if hasCtx {
		ctxSeg = barSt.gaugeStyle(maxCtx).Render(fmt.Sprintf("ctx %.0f%%", math.Floor(maxCtx)))
	}
	selfSeg := ""
	if m.statusLine.ShowSelfMem {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		selfSeg = barSt.muted.Render("self " + strings.TrimSpace(formatBytesMB(int64(ms.HeapAlloc))))
	}

	themeName := ""
	if m.themeIdx >= 0 && m.themeIdx < len(m.themes) {
		themeName = m.themes[m.themeIdx].name
	}
	rightFull := barSt.muted.Render(themeName + " · " + m.env.layout.LiveLayout)

	candidates := [][]string{}
	build := func(showRes, showBurn, showCtx, showSelf bool) []string {
		parts := []string{liveSeg}
		if showRes && m.statusLine.ShowResources {
			parts = append(parts, cpuSeg, ramSeg)
		}
		if showBurn && m.statusLine.ShowBurnRate {
			parts = append(parts, burnSeg)
		}
		if showCtx && ctxSeg != "" {
			parts = append(parts, ctxSeg)
		}
		if showSelf && selfSeg != "" {
			parts = append(parts, selfSeg)
		}
		return parts
	}

	candidates = append(candidates,
		build(true, true, true, true),
		build(true, true, true, false),
		build(true, true, false, false),
		build(true, false, false, false),
		build(false, false, false, false),
	)

	var left, right string
	for i, parts := range candidates {
		l := " " + strings.Join(parts, sep)
		r := ""
		if i < 2 {
			r = rightFull + " "
		}
		if width(l)+1+width(r) <= m.width {
			left, right = l, r
			break
		}
		if r != "" && width(l)+1 <= m.width {
			left, right = l, ""
			break
		}
	}
	if left == "" {
		left = truncate(" "+liveSeg, m.width)
	}
	gap := max(0, m.width-width(left)-width(right))
	pad := barSt.text.Render(strings.Repeat(" ", gap))
	return truncate(left+pad+right, m.width)
}
