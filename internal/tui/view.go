package tui

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/YashMahawa/cachezip/internal/engine"
	"github.com/YashMahawa/cachezip/internal/term"
)

// hit is a place the mouse can act on.
type hit struct {
	x, y, w, h int
	row        string // the row it belongs to, for ticking
	box        bool   // the tick box itself
	do         func()
}

var colours = map[string]uint8{"cyan": 36, "green": 32, "magenta": 35, "yellow": 33, "blue": 34, "none": 0}

var (
	plain = term.Style{}
	bold  = term.Style{Bold: true}
	faint = term.Style{Dim: true}
	good  = term.Style{FG: 32}
	alert = term.Style{FG: 33}
)

func (m *model) accent() term.Style {
	name := m.conf.Accent
	if m.intro != nil {
		name = m.intro.colour()
	}
	return term.Style{FG: colours[name], Bold: true}
}

// tone is the terminal's background moved toward its text colour, so surfaces
// suit any theme. It is 0 until the terminal has said what its colours are.
func (m *model) tone(share float64) uint32 {
	if m.colours < 2 {
		return 0
	}
	return term.Mix(m.bg, m.fg, share)
}

const (
	hoverTone  = 0.07
	cursorTone = 0.15
)

func (m *model) highlight(c *term.Canvas, x, y, w, h int) {
	c.Tint(x, y, w, h, m.tone(cursorTone), term.Style{Rev: true})
}

func (m *model) hit(x, y, w, h int, do func()) *hit {
	m.hits = append(m.hits, hit{x: x, y: y, w: w, h: h, do: do})
	return &m.hits[len(m.hits)-1]
}

func (m *model) render() *term.Canvas {
	c := term.NewCanvas(m.w, m.h)
	m.hits = m.hits[:0]
	if m.w < 40 || m.h < 10 {
		c.Put(0, 0, m.w, "Please make this window a little larger.", plain)
		return c
	}
	if m.intro != nil {
		m.drawIntro(c)
	} else {
		m.drawMain(c)
	}
	if len(m.dialog) > 0 {
		c.Fade()
		m.hits = m.hits[:0]
		m.drawDialog(c, m.dialog[len(m.dialog)-1])
	}
	if h := m.under(); h != nil && h.do != nil {
		c.Tint(h.x, h.y, h.w, h.h, m.tone(map[bool]float64{true: cursorTone + hoverTone, false: hoverTone}[m.onCursor(*h)]), term.Style{Under: true})
	}
	return c
}

// onCursor keeps the row under the cursor distinct when the mouse is on it too.
func (m *model) onCursor(h hit) bool {
	r := m.rows()
	return h.row != "" && m.cur[m.tab] < len(r) && r[m.cur[m.tab]].id == h.row
}

func (m *model) drawMain(c *term.Canvas) {
	acc := m.accent()
	c.Box(0, 0, m.w, m.h, faint)
	c.Put(2, 0, 12, " CacheZip ", acc)
	x0, width := 3, m.w-6

	// Pages.
	x := x0 - 1
	for i, name := range []string{"Caches", "Compressed", "Suggestions", "Settings"} {
		count := ""
		if i == tabCaches && len(m.items) > 0 {
			count = fmt.Sprintf(" %d", len(m.items))
		} else if i == tabCompressed {
			n := len(m.images)
			for _, it := range m.items {
				if m.plan(it) != nil {
					n++
				}
			}
			if n > 0 {
				count = fmt.Sprintf(" %d", n)
			}
		} else if i == tabSuggestions && m.looked {
			count = fmt.Sprintf(" %d", len(m.sugg))
		}
		w := term.Width(name+count) + 2
		st := faint
		if i == m.tab {
			st = acc
			m.highlight(c, x, 1, w, 1)
		}
		end := c.Put(x+1, 1, w, name, st)
		c.Put(end, 1, w, count, faint)
		if i == m.tab {
			m.highlight(c, x, 1, w, 1)
		}
		m.hit(x, 1, w, 1, func() { m.open(i) })
		x += w + 1
	}
	if m.scanning || m.looking {
		if room := m.w - 3 - x; room > 14 {
			c.Right(m.w-3, 1, room, m.spinner()+" looking for changes", faint)
		}
	}

	y, bottom := 3, m.h-5 // bottom is the last line of the body
	if m.h < 20 {
		y, bottom = 2, m.h-4
	}
	switch m.tab {
	case tabSettings:
		m.drawSettings(c, x0, y, width, bottom-y+1)
	default:
		y = m.drawSummary(c, x0, y, width)
		m.drawTable(c, x0, y, width, bottom-y+1)
	}

	// Status and keys.
	switch {
	case m.working != "" && !m.typing:
		m.drawWork(c, x0, m.h-3, width)
	case m.typing || m.filter != "":
		end := c.Put(x0, m.h-3, width, "Filter: ", faint)
		text := m.filter
		if m.typing {
			text += "▏"
		}
		c.Put(end, m.h-3, m.w-3-end, text, bold)
	case m.message != "" && m.failed:
		c.Put(x0, m.h-3, width, "! "+m.name(m.message), alert)
	case m.message != "":
		c.Put(x0, m.h-3, width, "✓ "+m.message, good)
	}
	m.drawKeys(c, x0-1, m.h-2, width+2)
}

func (m *model) spinner() string {
	if !m.conf.Animations {
		return "·"
	}
	return string([]rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")[m.frame%10])
}

type hint struct{ key, label, send string }

func (m *model) hints() []hint {
	switch {
	case m.typing:
		return []hint{{"Enter", "Keep", "enter"}, {"Esc", "Clear", "esc"}}
	case m.focus:
		return []hint{{"Enter", "Choose", "enter"}, {"Esc", "Back to the list", "esc"}}
	case m.tab == tabSettings:
		return []hint{{"← →", "Change", "right"}, {"u", "Apply choices now", "u"}, {"?", "Help", "?"}, {"q", "Quit", "q"}}
	}
	out := []hint{{"Enter", "Actions", "enter"}, {"Space", "Select", " "}, {"a", "All", "a"}, {"f", "Free space", "f"}, {"/", "Filter", "/"}, {"s", "Sort", "s"}, {"r", "Look again", "r"}, {"?", "Help", "?"}, {"q", "Quit", "q"}}
	if len(m.ticked) > 0 {
		out = slices.Insert(out, 1, hint{"Esc", "Clear", "esc"})
	} else if m.working != "" {
		out = slices.Insert(out, 0, hint{"Esc", "Stop", "esc"})
	}
	return out
}

func (m *model) drawKeys(c *term.Canvas, x, y, w int) {
	end := x + w
	for _, h := range m.hints() {
		n := term.Width(h.key+h.label) + 3
		if x+n > end {
			return
		}
		at := c.Put(x+1, y, n, h.key, bold)
		c.Put(at+1, y, n, h.label, faint)
		m.hit(x, y, n, 1, func() { m.key(h.send) })
		x += n + 1
	}
}

// drawSummary answers the page's one question and returns the next free line.
func (m *model) drawSummary(c *term.Canvas, x, y, w int) int {
	var total, free int64
	rows := m.rows()
	for _, r := range rows {
		total += r.size
		free += r.free
	}
	if m.tab == tabCompressed {
		if len(rows) == 0 {
			return y
		}
		var plans []engine.Unpack
		var full int64
		for _, r := range rows {
			plans = append(plans, *r.plan)
			full += r.plan.Unpacked
		}
		end := c.Put(x, y, w, engine.Bytes(max(0, full-total))+" ", term.Style{FG: good.FG, Bold: true})
		end = c.Put(end, y, w-end+x, "saved", plain)
		end = c.Put(end, y, w-end+x, fmt.Sprintf(" · %s kept as %s", engine.Bytes(full), engine.Bytes(total)), faint)
		if left := engine.Bytes(plans[0].Free) + " free on this disk"; end+term.Width(left)+3 < x+w {
			c.Right(x+w, y, w, left, faint)
		}
		fit, after := engine.FitAll(plans)
		text, st := fmt.Sprintf("Everything fits decompressed, leaving %s free.", engine.Bytes(after)), faint
		if fit < len(plans) {
			text, st = fmt.Sprintf("There is room to decompress %d of these %d.", fit, len(plans)), alert
		}
		c.Put(x, y+1, w, text, st)
		if m.h < 20 {
			return y + 2
		}
		return y + 3
	}
	if m.tab == tabSuggestions {
		if m.looked {
			end := c.Put(x, y, w, engine.Bytes(total)+" ", term.Style{FG: good.FG, Bold: true})
			c.Put(end, y, w-end+x, "in things you probably no longer need", plain)
		}
		return y + 2
	}
	var saved int64
	for _, r := range rows {
		if r.plan != nil {
			saved += max(0, r.plan.Unpacked-r.plan.Now)
		}
	}
	lead, tail := free, "can be freed"
	if free < 1<<20 && saved > 0 { // all done: say what it brought
		lead, tail = saved, "saved so far,"
		free = 0
	}
	end := c.Put(x, y, w, engine.Bytes(lead)+" ", term.Style{FG: good.FG, Bold: true})
	end = c.Put(end, y, w-end+x, tail, plain)
	end = c.Put(end, y, w-end+x, map[bool]string{true: " now ", false: " of "}[lead == saved && free == 0]+fmt.Sprintf("%s in %s", engine.Bytes(total), plural(len(rows), "cache")), faint)
	if free > 0 && end+18 < x+w {
		c.Put(end+3, y, 12, "Free space", m.accent())
		m.highlight(c, end+2, y, 12, 1)
		m.hit(end+2, y, 12, 1, m.freeSpace)
		end += 14
	}
	if left := engine.Bytes(m.free) + " free on this disk"; end+term.Width(left)+3 < x+w {
		c.Right(x+w, y, w, left, faint)
	}
	if m.h < 20 || total == 0 {
		return y + 1
	}
	// One strip for everything, each cache as long as its share.
	at := x
	for i, r := range rows {
		n := int(math.Round(float64(r.size) / float64(total) * float64(w)))
		if n < 2 || at+n > x+w {
			break
		}
		st := faint
		if i == m.cur[m.tab] {
			st = m.accent()
		}
		c.Put(at, y+1, n-1, strings.Repeat("━", n-1), st)
		m.hit(at, y+1, n-1, 1, func() { m.cur[m.tab] = i; m.focus = false })
		at += n
	}
	return y + 3
}

// drawTable places the list and the details of what is chosen.
func (m *model) drawTable(c *term.Canvas, x, y, w, h int) {
	rows := m.rows()
	full := m.conf.Layout != "compact"
	switch {
	case len(rows) == 0:
		m.focus = false
		m.drawEmpty(c, x, y, w, h)
	case full && w >= 104:
		side := max(44, min(64, w*36/100))
		left := w - side - 4
		m.drawList(c, x, y, left, h, rows)
		for j := range h {
			c.Put(x+left+1, y+j, 1, "│", faint)
		}
		m.drawPane(c, x+left+4, y, side, h, false)
	case full && h >= 24:
		pane := 14
		if w < 76 {
			pane = 17
		}
		pane = min(pane, h/2)
		m.drawList(c, x, y, w, h-pane-1, rows)
		c.Put(x, y+h-pane-1, w, strings.Repeat("─", w), faint)
		m.drawPane(c, x, y+h-pane, w, pane, w >= 76)
	case m.focus:
		m.drawPane(c, x, y, w, h, w >= 76)
	default:
		m.drawList(c, x, y, w, h, rows)
	}
}

func (m *model) drawEmpty(c *term.Canvas, x, y, w, h int) {
	title, note := "No build caches here yet", "Choose other folders to look in, under Settings."
	switch {
	case m.filter != "":
		title, note = "Nothing matches “"+m.filter+"”", "Esc clears the filter."
	case m.tab == tabCompressed:
		title, note = "Nothing is compressed yet", "What you compress or archive is listed here, with the room it needs to come back."
	case m.tab == tabSuggestions && m.looking:
		title, note = "Looking for old builds, duplicates and Docker leftovers", "This can take a moment the first time."
	case m.tab == tabSuggestions:
		title, note = "Nothing to tidy up", "Old builds and duplicate caches show up here."
	case m.scanning:
		p, _ := m.progress.Load().(string)
		title, note = "Looking for build caches", m.name(p)
	}
	at := y + max(0, h/2-1)
	note = term.Tail(note, w)
	c.Put(x+(w-term.Width(title))/2, at, w, title, bold)
	c.Put(x+(w-term.Width(note))/2, at+1, w, note, faint)
}

func (m *model) drawList(c *term.Canvas, x, y, w, h int, rows []row) {
	caches := m.tab == tabCaches
	type column struct {
		title, sort string
		w           int
		value       func(row) (string, term.Style)
	}
	size := column{"Size", "size", 9, func(r row) (string, term.Style) { return engine.Bytes(r.size), plain }}
	cols := []column{size}
	if m.tab == tabCompressed {
		cols[0].title, cols[0].sort = "Now", ""
		if w >= 46 {
			cols = append(cols, column{"Unpacked", "", 9, func(r row) (string, term.Style) { return engine.Bytes(r.plan.Unpacked), plain }})
		}
		if w >= 62 {
			cols = append(cols, column{"Free after", "", 10, func(r row) (string, term.Style) {
				if !r.plan.Fits {
					return "–", faint
				}
				return engine.Bytes(r.plan.FreeAfter), faint
			}})
		}
		cols = append(cols, column{"Room", "", 12, func(r row) (string, term.Style) {
			if r.state == "fits" {
				return r.state, good
			}
			return r.state, alert
		}})
	} else if caches {
		if w >= 50 {
			cols = append(cols, column{"Can free", "saving", 10, func(r row) (string, term.Style) {
				if r.free == 0 {
					return "–", faint
				}
				return engine.Bytes(r.free), good
			}})
		}
		if w >= 76 {
			cols = append(cols, column{"Last used", "oldest", 11, func(r row) (string, term.Style) { return r.used, faint }})
		}
		if w >= 62 {
			cols = append(cols, column{"State", "", 12, func(r row) (string, term.Style) {
				if r.state == "not mounted" {
					return r.state, alert
				}
				if r.state == "–" || r.state == "left alone" {
					return r.state, faint
				}
				return r.state, plain
			}})
		}
	} else {
		if w >= 50 {
			cols = append(cols, column{"Kind", "", 14, func(r row) (string, term.Style) { return r.used, plain }})
		}
		if w >= 66 {
			cols = append(cols, column{"Risk", "", 12, func(r row) (string, term.Style) {
				if r.state == "rebuilds" {
					return r.state, faint
				}
				return r.state, alert
			}})
		}
	}
	right := x + w
	for _, col := range cols {
		right -= col.w + 1
	}
	bar := 0
	if caches && w >= 96 {
		bar = min(28, w/6)
		right -= bar + 2
	}
	nameX := x + 6
	nameW := right - nameX - 1

	// The box in the head selects everything.
	all, st := "[ ]", faint
	if n := len(m.ticked); n > 0 {
		all, st = "[-]", m.accent()
		if n == len(rows) {
			all = "[x]"
		}
	}
	c.Put(x+2, y, 3, all, st)
	m.hit(x+1, y, 5, 1, m.tickAll)

	// Column heads; the ones that can sort are clickable.
	c.Put(nameX, y, nameW, "Folder", faint)
	at := right
	if bar > 0 {
		at += bar + 2
	}
	for _, col := range cols {
		at += col.w + 1
		title, st := col.title, faint
		if caches && col.sort != "" {
			if col.sort == m.conf.Sort {
				title, st = title+" ▾", plain
			}
			m.hit(at-col.w, y, col.w, 1, func() { m.sortBy(col.sort) })
		}
		c.Right(at, y, col.w, title, st)
	}
	y++
	h--

	// Roomy when there is space, dense when there is a lot to show.
	n, per := len(rows), 1
	if m.conf.Layout != "compact" {
		if n*3 <= h {
			per = 3
		} else if n*2 <= h {
			per = 2
		}
	}
	show := max(1, h/per)
	cur := max(0, min(m.cur[m.tab], n-1))
	m.cur[m.tab] = cur
	top := max(0, min(m.top[m.tab], n-show))
	top = max(min(top, cur), cur-show+1)
	m.top[m.tab] = top
	var biggest int64 = 1
	for _, r := range rows {
		biggest = max(biggest, r.size)
	}
	lines := min(per, 2)
	for i := top; i < n && i < top+show; i++ {
		r := rows[i]
		ry := y + (i-top)*per
		if per == 3 {
			ry++ // air above, not below
		}
		if ry >= y+h {
			break
		}
		box, st := "[ ]", faint
		if m.ticked[r.id] {
			box, st = "[x]", m.accent()
		}
		c.Put(x+2, ry, 3, box, st)
		name := plain
		if i == cur {
			name = bold
			c.Put(x, ry, 1, "▌", m.accent())
			if lines == 2 {
				c.Put(x, ry+1, 1, "▌", m.accent())
			}
		}
		if lines == 2 {
			c.Put(nameX, ry, nameW, m.short(r.path), name)
			under := m.name(r.path)
			if r.sugg != nil && r.item == nil {
				under = r.sugg.Why
				c.Put(nameX, ry+1, w-8, under, faint)
			} else {
				c.Put(nameX, ry+1, w-8, term.Tail(under, w-8), faint)
			}
		} else {
			c.Put(nameX, ry, nameW, term.Tail(m.name(r.path), nameW), name)
		}
		at := right
		t := m.taskOf(r.id)
		if bar > 0 && t != nil && t.state == running {
			m.drawBar(c, at, ry, bar, t)
			at += bar + 2
		} else if bar > 0 {
			long := max(1, int(math.Round(float64(bar)*float64(r.size)/float64(biggest))))
			green := int(math.Round(float64(long) * float64(r.free) / float64(max(1, r.size))))
			c.Put(at, ry, long, strings.Repeat("━", max(0, long-green)), faint)
			c.Put(at+long-green, ry, green, strings.Repeat("━", max(0, green)), good)
			at += bar + 2
		}
		for k, col := range cols {
			at += col.w + 1
			v, st := col.value(r)
			if t != nil && k == len(cols)-1 && !(t.state == done && m.working == "" && !m.scanning) { // how its work is going comes first
				v, st = m.status(t), m.taskStyle(t)
			}
			c.Right(at, ry, col.w, v, st)
		}
		if i == cur {
			m.highlight(c, x, ry, w, lines)
		}
		m.hit(x, ry, w, lines, func() {
			if m.cur[m.tab] == i && !m.focus {
				m.focus = true // a second click, as Enter does
				return
			}
			m.cur[m.tab], m.focus = i, false
			if len(m.ticked) == 0 {
				m.act = -1
			}
		}).row = r.id
		b := m.hit(x+1, ry, 5, lines, func() { m.tick(r.id, !m.ticked[r.id]) })
		b.row, b.box = r.id, true
	}
	if n > show { // where in the list this is
		size := max(1, h*show/n)
		c.Put(x+w, y+(h-size)*top/max(1, n-show), 1, "┃", faint)
		for j := 1; j < size; j++ {
			c.Put(x+w, y+(h-size)*top/max(1, n-show)+j, 1, "┃", faint)
		}
	}
}

func (m *model) taskStyle(t *task) term.Style {
	switch t.state {
	case waiting, stopped:
		return faint
	case running:
		return m.accent()
	case done:
		return good
	}
	return alert
}

func (m *model) drawBar(c *term.Canvas, x, y, w int, t *task) {
	share, _ := t.progress.Share()
	n := int(math.Round(share * float64(w)))
	c.Put(x, y, w, strings.Repeat("━", w), faint)
	c.Put(x, y, n, strings.Repeat("━", n), m.accent())
}

// drawWork is the line about the queue as a whole.
func (m *model) drawWork(c *term.Canvas, x, y, w int) {
	t := m.current()
	if t == nil {
		return
	}
	var freed int64
	over := 0
	for _, o := range m.queue {
		freed += o.freed
		if !o.active() {
			over++
		}
	}
	right := ""
	if n := len(m.queue); n > 1 {
		right = fmt.Sprintf("%d of %d", over+1, n)
	}
	if freed > 0 {
		right += " · freed " + engine.Bytes(freed)
	}
	c.Right(x+w, y, w/2, right, faint)
	room := w - term.Width(right) - 2
	end := c.Put(x, y, room, m.spinner()+" "+t.verb+" ", m.accent())
	end = c.Put(end, y, max(0, x+room-end), t.name, plain)
	text := t.progress.Phase()
	if share, ok := t.progress.Share(); ok {
		if x+room-end > 34 {
			m.drawBar(c, end+2, y, 16, t)
			end += 18
		}
		text = fmt.Sprintf("%d%% %s", int(share*100), text)
	}
	if x+room-end > 4 {
		c.Put(end+2, y, x+room-end-2, text, faint)
	}
}

type fact struct {
	name, value string
	st          term.Style
}

func unpackFacts(p *engine.Unpack) []fact {
	out := []fact{{"Unpacked", engine.Bytes(p.Unpacked), plain}}
	switch {
	case p.Fits && p.Tight:
		return append(out, fact{"Room", fmt.Sprintf("tight: leaves only %s free", engine.Bytes(p.FreeAfter)), alert})
	case p.Fits:
		return append(out, fact{"Room", fmt.Sprintf("fits, leaves %s free", engine.Bytes(p.FreeAfter)), good})
	}
	return append(out, fact{"Room", p.Why, alert})
}

// drawPane shows the facts about the targets and what can be done with them.
func (m *model) drawPane(c *term.Canvas, x, y, w, h int, split bool) {
	on := m.targets()
	if len(on) == 0 {
		return
	}
	factsW := w
	if split {
		factsW = w*45/100 - 2
	}
	var title, sub string
	var facts []fact
	if len(on) > 1 {
		var size, free int64
		for _, r := range on {
			size += r.size
			free += r.free
		}
		title, sub = fmt.Sprintf("%d selected", len(on)), "Esc clears the selection"
		facts = []fact{{"Together", engine.Bytes(size), plain}}
		if m.tab == tabCompressed {
			var plans []engine.Unpack
			for _, r := range on {
				plans = append(plans, *r.plan)
			}
			fit, after := engine.FitAll(plans)
			facts = append(facts, fact{"Would fit", fmt.Sprintf("%d of %d", fit, len(on)), map[bool]term.Style{true: good, false: alert}[fit == len(on)]}, fact{"Free after", engine.Bytes(after), plain})
		}
		if m.tab == tabCaches {
			facts = append(facts, fact{"Can free", engine.Bytes(free), good})
		}
	} else if r := on[0]; r.sugg != nil {
		title, sub = m.short(r.path), m.name(r.path)
		facts = []fact{{"Size", engine.Bytes(r.size), plain}, {"Why", r.sugg.Why, plain}}
		if r.sugg.Keeps != "" {
			facts = append(facts, fact{"Stays", m.name(r.sugg.Keeps), plain})
		}
		if r.plan != nil {
			facts = append(facts, unpackFacts(r.plan)...)
		} else if r.sugg.Risk == "rebuilds" {
			facts = append(facts, fact{"Risk", "none: it can be built again", good})
		} else {
			facts = append(facts, fact{"Risk", "make sure you do not need it", alert})
		}
	} else {
		it := r.item
		title, sub = m.short(r.path), m.name(r.path)
		facts = []fact{{"Size", engine.Bytes(it.Size), plain}}
		switch {
		case it.Archived:
		case it.Live != nil:
			facts = append(facts, fact{"Holds", engine.Bytes(it.Logical) + " of files, compressed", good}, fact{"New", engine.Bytes(it.Live.New) + " not compressed yet", plain})
		default:
			facts[0].value += " in " + plural(it.Files, "file")
			facts = append(facts, fact{"Can free", "about " + engine.Bytes(it.Saving), good})
		}
		if r.plan != nil {
			facts = append(facts, unpackFacts(r.plan)...)
		}
		facts = append(facts, fact{"Last used", r.used, plain})
		if d := time.Since(it.MeasuredAt); !it.MeasuredAt.IsZero() && d > time.Hour {
			facts = append(facts, fact{"Measured", fmt.Sprintf("%d h ago; r measures again", int(d.Hours())), plain})
		}
		if it.Shared > 0 {
			facts = append(facts, fact{"Shared", engine.Bytes(it.Shared) + " with a store elsewhere", plain})
		}
		if it.Proof != "" {
			facts = append(facts, fact{"Rebuildable", it.Proof, plain})
		} else {
			facts = append(facts, fact{"Rebuildable", "not proven", alert})
		}
	}
	if t := m.taskOf(on[0].id); len(on) == 1 && t != nil {
		text := t.verb + ", " + m.status(t)
		switch {
		case t.state == waiting:
			text = t.verb + " is queued"
		case t.state == running && t.progress.Phase() != "":
			text = m.status(t) + ", " + t.progress.Phase()
		case t.state == done:
			text = t.text
		case t.err != nil && t.state == failed:
			text = t.err.Error()
		}
		facts = slices.Insert(facts, 0, fact{"Now", text, m.taskStyle(t)})
	}
	c.Put(x, y, factsW, title, bold)
	c.Put(x, y+1, factsW, term.Tail(sub, factsW), faint)
	at := y + 3
	for _, f := range facts {
		if at >= y+h {
			break
		}
		c.Put(x, at, 12, f.name, faint)
		for i, l := range term.Wrap(f.value, factsW-13) {
			if i == 3 || at >= y+h {
				break
			}
			c.Put(x+13, at, factsW-13, l, f.st)
			at++
		}
	}
	ax, ay, aw := x-1, at+1, w+1
	if split {
		ax, ay, aw = x+factsW+3, y, w-factsW-3
	}
	if ay >= y+h {
		return
	}
	list := m.actions()
	var opts []option
	for _, a := range list {
		o := option{label: a.label, note: a.note, blocked: a.blocked, pick: func() { m.choose(a) }}
		if a.suggested {
			o.tag = "suggested"
		}
		opts = append(opts, o)
	}
	m.drawOptions(c, ax, ay, aw, y+h-ay, opts, m.actionCursor(list), m.focus)
}

// drawOptions lists choices, with their notes where there is room, and returns
// the height used. Only an active list shows its cursor.
func (m *model) drawOptions(c *term.Canvas, x, y, w, h int, opts []option, cur int, active bool) int {
	notes, n := 0, len(opts)
	for _, o := range opts {
		if o.note != "" || o.blocked != "" {
			notes++
		}
	}
	all := n+notes <= h
	air := all && n+notes+n-1 <= h && notes > 0
	show := n
	if !all {
		show = max(1, min(n, h-1))
	}
	top := max(0, min(cur-show/2, n-show))
	at := y
	for i := top; i < top+show && at < y+h; i++ {
		o := opts[i]
		lines := 1
		st := plain
		note := o.note
		if o.blocked != "" {
			st, note = faint, o.blocked
		}
		if active && i == cur && o.blocked == "" {
			st = bold
		}
		end := c.Put(x+2, at, w-3, o.label, st)
		if o.tag != "" {
			c.Put(end+2, at, x+w-end-3, o.tag, m.accent())
		}
		if note != "" && (all || i == cur) && at+1 < y+h {
			indent := 2
			if strings.HasPrefix(o.label, "[") {
				indent = 6
			}
			c.Put(x+indent, at+1, w-indent-1, note, faint)
			lines = 2
		}
		if active && i == cur {
			for j := range lines {
				c.Put(x, at+j, 1, "▌", m.accent())
			}
			m.highlight(c, x, at, w, lines)
		}
		m.hit(x, at, w, lines, o.pick) // a blocked one says why, in full
		at += lines
		if air {
			at++
		}
	}
	return at - y
}

func (m *model) drawDialog(c *term.Canvas, d *dialog) {
	w := min(74, m.w-4)
	inner := w - 6
	var body []line
	for _, l := range d.body() {
		if l.text == "" || strings.HasPrefix(l.text, " ") || strings.Contains(l.text, "   ") {
			body = append(body, l)
			continue
		}
		for _, t := range term.Wrap(l.text, inner) {
			body = append(body, line{t, l.dim, l.warn})
		}
	}
	var opts []option
	if d.options != nil {
		opts = d.options()
	}
	d.cur = max(0, min(d.cur, len(opts)-1))
	need := len(opts)
	for _, o := range opts {
		if o.note != "" {
			need++
		}
	}
	h := len(body) + 4
	if len(opts) > 0 {
		h += need + 1
	}
	if h > m.h-2 { // the choices matter more than the last lines of text
		h = m.h - 2
		if len(opts) > 0 {
			keep := max(1, h-5-min(need, max(3, h/2)))
			body = body[:min(len(body), keep)]
		} else {
			body = body[:min(len(body), h-4)]
		}
	}
	x, y := (m.w-w)/2, (m.h-h)/2
	c.Clear(x-1, y, w+2, h)
	c.Box(x, y, w, h, m.accent())
	c.Put(x+2, y, w-4, " "+term.Head(d.title, w-6)+" ", bold)
	at := y + 2
	for _, l := range body {
		st := plain
		if l.dim {
			st = faint
		} else if l.warn {
			st = alert
		}
		c.Put(x+3, at, inner, l.text, st)
		at++
	}
	if len(opts) > 0 {
		m.drawOptions(c, x+1, at+1, w-2, y+h-1-at-1, opts, d.cur, true)
	}
}

func (m *model) drawSettings(c *term.Canvas, x, y, w, h int) {
	all := m.settingRows()
	cur := max(0, min(m.cur[tabSettings], len(all)-1))
	m.cur[tabSettings] = cur
	side := 0
	if w >= 84 {
		side = 17
	}
	// Try the roomiest arrangement that fits, else scroll the tightest.
	groups := 0
	for i, s := range all {
		if i == 0 || all[i-1].Group != s.Group {
			groups++
		}
	}
	headers := groups
	if side > 0 {
		headers = 0
	}
	each, gap := 2, 1
	if len(all)*2+headers+groups-1 > h {
		each = 1
	}
	if len(all)*each+headers+groups > h {
		gap = 0
	}
	type block struct{ y, h int }
	var blocks []block
	at := 0
	for i, s := range all {
		if i == 0 || all[i-1].Group != s.Group {
			if i > 0 {
				at += gap
			}
			if side == 0 {
				at++
			}
		}
		n := each
		if i == cur {
			n = 2
		}
		blocks = append(blocks, block{at, n})
		at += n
	}
	skip := 0
	if at > h {
		skip = max(0, min(blocks[cur].y-h/2, at-h))
	}
	labelX := x + side
	controlX := labelX + 32
	if w < 70 {
		controlX = labelX + 24
	}
	for i, s := range all {
		by := y + blocks[i].y - skip
		if by >= y+h {
			break
		}
		if i == 0 || all[i-1].Group != s.Group {
			gx, gy := x, by
			if side == 0 {
				gy--
			}
			if gy >= y {
				c.Put(gx, gy, 20, s.Group, bold)
			}
		}
		if by < y {
			continue
		}
		name := plain
		if i == cur {
			name = bold
			for j := range min(blocks[i].h, y+h-by) {
				c.Put(labelX, by+j, 1, "▌", m.accent())
			}
			m.highlight(c, labelX, by, x+w-labelX, min(blocks[i].h, y+h-by))
		}
		m.hit(labelX, by, x+w-labelX, blocks[i].h, func() { m.cur[tabSettings] = i })
		c.Put(labelX+2, by, controlX-labelX-3, s.Label, name)
		if blocks[i].h == 2 && by+1 < y+h {
			c.Put(labelX+2, by+1, x+w-labelX-3, s.Help, faint)
		}
		cx := controlX
		if s.List {
			var names []string
			for _, v := range s.Values {
				if s.Key == "agents" {
					names = append(names, v)
					continue
				}
				names = append(names, m.name(v))
			}
			text := strings.Join(names, ", ")
			if text == "" {
				text = "none"
			}
			button := " Edit "
			end := c.Put(cx+1, by, x+w-cx-len(button)-2, text, faint)
			c.Put(end+1, by, len(button), button, m.accent())
			m.hit(end+1, by, len(button), 1, func() { m.cur[tabSettings] = i; m.editList(s.Key) })
			continue
		}
		choices := s.Choices
		if s.Value != "" && !slices.Contains(choices, s.Value) {
			choices = append([]string{s.Value}, choices...)
		}
		wide := 0
		for _, v := range choices {
			wide += len(v) + 3
		}
		if cx+wide > x+w { // no room for all: show the one in force
			c.Put(cx+1, by, 1, "‹", plain)
			c.Put(cx+len(s.Value)+5, by, 1, "›", plain)
			m.hit(cx, by, 3, 1, func() { m.cur[tabSettings] = i; m.key("left") })
			m.hit(cx+len(s.Value)+4, by, 3, 1, func() { m.cur[tabSettings] = i; m.key("right") })
			cx += 3
			choices = []string{s.Value}
		}
		for _, v := range choices {
			text, st := " "+v+" ", faint
			if v == s.Value {
				st = m.accent()
				if s.Key == "accent" {
					st.FG = colours[v]
				}
			}
			c.Put(cx, by, len(text), text, st)
			if v == s.Value {
				tone := cursorTone
				if i == cur {
					tone *= 2 // stands out from the row's own tint
				}
				c.Tint(cx, by, len(text), 1, m.tone(tone), term.Style{Rev: true})
			}
			m.hit(cx, by, len(text), 1, func() { m.cur[tabSettings] = i; m.set(s, v) })
			cx += len(text) + 1
		}
	}
}
