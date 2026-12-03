package tui

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

// docTabView displays a referenced Markdown file inside a scrollable,
// searchable non-destructive tab.
type docTabView struct {
	env     *env
	w, h    int
	path    string
	title   string
	raw     string
	lines   []string
	plain   []string
	renderW int
	offset  int

	find     textInput
	finding  bool
	query    string
	matches  []int // line indices matching query
	matchSet map[int]bool
	match    int
}

func newDocTabView(e *env, path, title, content string) *docTabView {
	d := &docTabView{
		env:   e,
		path:  path,
		title: title,
		raw:   content,
		find:  newTextInput(),
	}
	d.find.Prompt = "find: "
	d.find.Placeholder = "text in document"
	d.find.SetStyles(inputStyles(e.st))
	return d
}

func (d *docTabView) Init() tea.Cmd { return nil }

func (d *docTabView) SetSize(w, h int) tea.Cmd {
	d.w, d.h = w, h
	d.find.SetWidth(max(1, w/2))
	d.relayout()
	return nil
}

func (d *docTabView) Capturing() bool { return d.finding }

func (d *docTabView) Hints() []key.Binding {
	k := d.env.keys
	if d.finding {
		return []key.Binding{hint("enter", "keep"), hint("esc", "close")}
	}
	hints := []key.Binding{k.Find}
	if len(d.matches) > 0 {
		hints = append(hints, k.NextMatch, k.PrevMatch)
	}
	return append(hints, k.CloseTab, k.Back)
}

func (d *docTabView) setContent(title, content string) {
	d.title = title
	d.raw = content
	d.plain = nil
	d.renderW = 0
	d.relayout()
}

func (d *docTabView) textW() int     { return max(d.w-gutter-1, 8) }
func (d *docTabView) bodyH() int     { return max(d.h-1, 0) }
func (d *docTabView) maxOffset() int { return max(len(d.lines)-d.bodyH(), 0) }

func (d *docTabView) relayout() {
	if d.w <= 0 {
		return
	}
	w := d.textW()
	if w != d.renderW {
		d.renderW = w
		if d.env.st.noMarkdown {
			ls := paragraphs(d.raw, w)
			d.lines = make([]string, len(ls))
			for i, l := range ls {
				d.lines[i] = d.env.st.text.Render(l)
			}
		} else {
			d.lines = renderMarkdownLines(d.env.st, d.raw, w)
		}
		d.plain = make([]string, len(d.lines))
		for i, l := range d.lines {
			d.plain[i] = strings.ToLower(sanitize(l))
		}
		if d.query != "" {
			d.search(false)
		}
	}
	d.scrollTo(d.offset)
}

func (d *docTabView) scrollBy(delta int) { d.scrollTo(d.offset + delta) }

func (d *docTabView) scrollTo(off int) {
	d.offset = min(max(off, 0), d.maxOffset())
}

func (d *docTabView) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case themeMsg:
		d.find.SetStyles(inputStyles(d.env.st))
		d.renderW = 0
		d.relayout()
	case tea.KeyPressMsg:
		if d.finding {
			return d.findKey(msg)
		}
		return d.key(msg)
	case tea.PasteMsg:
		if d.finding {
			return d.findEdit(msg)
		}
	case tea.MouseWheelMsg:
		d.scrollBy(wheelDelta(msg))
	}
	return nil
}

func (d *docTabView) key(msg tea.KeyPressMsg) tea.Cmd {
	k := d.env.keys
	page := max(d.bodyH()-1, 1)
	switch {
	case key.Matches(msg, k.Up):
		d.scrollBy(-1)
	case key.Matches(msg, k.Down):
		d.scrollBy(1)
	case key.Matches(msg, k.PageUp):
		d.scrollBy(-page)
	case key.Matches(msg, k.PageDown):
		d.scrollBy(page)
	case key.Matches(msg, k.Top):
		d.scrollTo(0)
	case key.Matches(msg, k.Bottom):
		d.scrollTo(d.maxOffset())
	case key.Matches(msg, k.Find):
		d.finding = true
		return d.find.Focus()
	case key.Matches(msg, k.NextMatch):
		d.step(1)
	case key.Matches(msg, k.PrevMatch):
		d.step(-1)
	case key.Matches(msg, k.Back):
		if d.query != "" {
			d.clearFind()
			return nil
		}
		return goBack
	}
	return nil
}

func (d *docTabView) findKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "esc":
		d.clearFind()
		return nil
	case "enter":
		d.finding = false
		d.find.Blur()
		if d.query == "" {
			d.find.Reset()
		}
		return nil
	}
	return d.findEdit(msg)
}

func (d *docTabView) findEdit(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	d.find, cmd = d.find.Update(msg)
	if q := strings.ToLower(strings.TrimSpace(d.find.Value())); q != d.query {
		d.query = q
		d.search(true)
	}
	return cmd
}

func (d *docTabView) clearFind() {
	d.finding = false
	d.find.Blur()
	d.find.Reset()
	d.query, d.matches, d.matchSet, d.match = "", nil, nil, 0
}

func (d *docTabView) search(jump bool) {
	prev := -1
	if d.match < len(d.matches) {
		prev = d.matches[d.match]
	}
	d.matches, d.match = d.matches[:0], 0
	clear(d.matchSet)
	if d.query == "" {
		return
	}
	if d.matchSet == nil {
		d.matchSet = make(map[int]bool)
	}
	for i, l := range d.plain {
		if strings.Contains(l, d.query) {
			d.matches = append(d.matches, i)
			d.matchSet[i] = true
		}
	}
	if !jump {
		if j, ok := slices.BinarySearch(d.matches, prev); ok {
			d.match = j
		}
		return
	}
	if len(d.matches) > 0 {
		for j, lineIdx := range d.matches {
			if lineIdx >= d.offset {
				d.match = j
				break
			}
		}
		d.revealMatch()
	}
}

func (d *docTabView) step(delta int) {
	if len(d.matches) == 0 {
		return
	}
	d.match = (d.match + delta + len(d.matches)) % len(d.matches)
	d.revealMatch()
}

func (d *docTabView) revealMatch() {
	lineIdx := d.matches[d.match]
	if lineIdx < d.offset || lineIdx >= d.offset+d.bodyH() {
		d.scrollTo(lineIdx - d.bodyH()/3)
	}
}

func (d *docTabView) View() string {
	if d.w <= 0 || d.h <= 0 {
		return ""
	}
	st := d.env.st
	lines := make([]string, 0, d.h)
	lines = append(lines, d.header())
	if len(d.lines) == 0 {
		lines = append(lines, "", " "+st.muted.Render("Empty Markdown document."))
		return clip(strings.Join(lines, "\n"), d.w, d.h)
	}
	cur := -1
	if d.match < len(d.matches) {
		cur = d.matches[d.match]
	}
	end := min(d.offset+d.bodyH(), len(d.lines))
	for i := d.offset; i < end; i++ {
		mark := "  "
		switch {
		case i == cur:
			mark = st.marker.Render("▶ ")
		case d.matchSet[i]:
			mark = st.accent.Render("• ")
		}
		lines = append(lines, mark+d.lines[i])
	}
	return clip(strings.Join(lines, "\n"), d.w, d.h)
}

func (d *docTabView) header() string {
	st := d.env.st
	g := st.glyphSet()
	var left, right string
	switch {
	case d.finding:
		left = d.find.View()
	case d.query != "":
		left = st.accent.Render("find: ") + st.text.Render(truncate(d.query, d.w/3))
	default:
		left = st.accent.Render(g.folder+" ") + st.bold.Render(oneLine(d.title)) +
			st.muted.Render("  "+truncateLeft(d.env.homePath(d.path), max(d.w/3, 12)))
	}
	if d.query != "" {
		if len(d.matches) == 0 {
			right = st.err.Render("no match")
		} else {
			right = st.text.Render(itoa(d.match+1)+"/"+itoa(len(d.matches))) + st.muted.Render(" matches")
		}
	} else {
		total := len(d.lines)
		pos := "end"
		if total > d.bodyH() && d.offset < d.maxOffset() {
			pct := 100 * (d.offset + d.bodyH()) / max(total, 1)
			pos = itoa(pct) + "%"
		}
		right = st.muted.Render(itoa(total) + plural(total, " line", " lines") + " · " + pos)
	}
	pad := " "
	if st.typo.Density == "comfortable" && d.w >= 40 {
		pad = "  "
	}
	left = pad + left
	room := d.w - width(right) - 2 - len(pad)
	if room < 12 {
		right, room = "", d.w-2
	}
	left = truncate(left, room)
	return left + strings.Repeat(" ", max(1, d.w-width(left)-width(right)-len(pad))) + right
}
