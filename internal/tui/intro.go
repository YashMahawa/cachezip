package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/YashMahawa/cachezip/internal/engine"
	"github.com/YashMahawa/cachezip/internal/term"
)

// The introduction asks a few questions. Nothing is written until the end.
type intro struct {
	step       int
	cur        int
	folders    []string
	chosen     map[string]bool
	prefer     string
	idle       int
	background bool
	accent     string
	agents     []engine.Agent // those found here, or all if there are none
	teach      map[string]bool
	mount      bool // compressing here means the mount
}

const (
	introAsks     = 6 // questions, after the welcome and before the summary
	squeezeFrames = 16
)

var accents = []string{"cyan", "green", "magenta", "yellow", "blue", "none"}

// colour follows the cursor while choosing, so each one can be seen.
func (in *intro) colour() string {
	if in.step == 6 {
		return accents[in.cur%len(accents)]
	}
	return in.accent
}

func (m *model) startIntro() {
	in := &intro{chosen: map[string]bool{}, idle: m.conf.IdleDays, prefer: m.conf.Prefer, accent: m.conf.Accent,
		background: !m.conf.Onboarded || m.env.ScheduleInstalled(), mount: engine.UsesMount(m.env.Home)}
	for _, name := range []string{"code", "Code", "projects", "Projects", "src", "dev", "Developer", "repos", "work", "workspace"} {
		p := filepath.Join(m.env.Home, name)
		if i, err := os.Stat(p); err == nil && i.IsDir() {
			// Case-insensitive disks report Code and code as the same folder.
			if !slices.ContainsFunc(in.folders, func(f string) bool { j, _ := os.Stat(f); return os.SameFile(i, j) }) {
				in.folders = append(in.folders, p)
			}
		}
	}
	// Looking everywhere is the safe default: nothing is missed, nothing is touched.
	in.chosen[m.env.Home] = true
	if m.conf.Onboarded {
		clear(in.chosen)
		for _, r := range m.conf.Roots {
			if r != m.env.Home && !slices.Contains(in.folders, r) {
				in.folders = append(in.folders, r)
			}
			in.chosen[r] = true
		}
	}
	// Those found are ticked, except on a later visit, which shows what is there.
	in.teach = map[string]bool{}
	all := m.env.Agents()
	for _, a := range all {
		if a.Found || a.Installed {
			in.agents = append(in.agents, a)
			in.teach[a.Key] = a.Installed || !m.conf.Onboarded
		}
	}
	if len(in.agents) == 0 {
		in.agents = all
	}
	m.intro, m.frame, m.dialog = in, 0, nil
}

func (m *model) introGo(step int) {
	in := m.intro
	if step < 0 {
		m.endIntro(false)
		return
	}
	in.step, in.cur = step, 0
	// Start on the answer already given.
	switch step {
	case 1:
		in.cur = len(in.folders) + 1
	case 2:
		in.cur = slices.Index([]string{"auto", "compress", "archive"}, in.prefer)
	case 3:
		in.cur = slices.Index([]int{7, 14, 30, 60}, in.idle)
	case 4:
		if !in.background {
			in.cur = 1
		}
	case 5:
		in.cur = len(in.agents)
	case 6:
		in.cur = slices.Index(accents, in.accent)
	}
	in.cur = max(0, in.cur)
}

func (m *model) introKey(k string) {
	_, _, opts := m.introPage()
	switch k {
	case "esc", "left", "backspace":
		m.introGo(m.intro.step - 1)
	case "q":
		m.quit = true
	default:
		pickKey(k, opts, &m.intro.cur)
	}
}

func (m *model) endIntro(save bool) {
	in := m.intro
	m.intro = nil
	if save {
		var roots []string
		for _, f := range in.folders {
			if in.chosen[f] {
				roots = append(roots, f)
			}
		}
		if len(roots) == 0 || in.chosen[m.env.Home] {
			roots = []string{m.env.Home}
		}
		err := m.env.SetRoots(roots)
		for _, kv := range [][2]string{{"prefer", in.prefer}, {"idle-days", fmt.Sprint(in.idle)}, {"accent", in.accent}} {
			if err == nil {
				err = m.env.Set(kv[0], "", kv[1])
			}
		}
		if err == nil && in.background != m.env.ScheduleInstalled() {
			err = m.env.Set("background", "", map[bool]string{true: "on", false: "off"}[in.background])
		}
		for _, a := range in.agents {
			if err == nil && in.teach[a.Key] != a.Installed {
				err = m.env.Teach(a.Key, in.teach[a.Key])
			}
		}
		if err != nil {
			m.fail(err)
		} else {
			m.say("All set. Pick a folder and press Enter to see what you can do.")
		}
	}
	if err := m.env.FinishIntro(); err != nil {
		m.fail(err)
	}
	m.reload()
	m.scan()
}

// introPage is the current question: its title, a line below it, and the answers.
func (m *model) introPage() (title, text string, opts []option) {
	in := m.intro
	next := func(set func()) func() { return func() { set(); m.introGo(in.step + 1) } }
	switch in.step {
	case 0:
		return "Build folders hoard your disk. Let's squeeze them.", "Six quick questions. Nothing is touched along the way.",
			[]option{{label: "Let's go", pick: next(func() {})}, {label: "Skip, use the defaults", pick: func() { m.endIntro(false) }}}
	case 1:
		box := func(path, label, note string) option {
			return option{label: check(in.chosen[path]) + label, note: note, pick: func() {
				on := !in.chosen[path]
				// The whole home and single folders exclude each other.
				if on && path == m.env.Home {
					clear(in.chosen)
				} else if on {
					delete(in.chosen, m.env.Home)
				}
				in.chosen[path] = on
			}}
		}
		opts = append(opts, box(m.env.Home, "My whole home folder", "finds everything"))
		for _, f := range in.folders {
			opts = append(opts, box(f, m.name(f), ""))
		}
		return "Where should it look?", "Looking only reads. Fewer folders make it quicker.", append(opts, option{label: "Continue", pick: next(func() {})})
	case 2:
		note := "nearly all tools notice nothing; new files get compressed too"
		if in.mount {
			note = "read through a mount, so builds are a little slower"
		}
		return "How would you like to save space?", "This decides what is suggested. You still choose for each folder.", []option{
			{label: "Decide for me", tag: "recommended", note: "by how you use each folder and what your disk can do", pick: next(func() { in.prefer = "auto" })},
			{label: "Keep folders usable, but compressed", note: note, pick: next(func() { in.prefer = "compress" })},
			{label: "Pack away what I don't use", note: "smallest; restored before you build again", pick: next(func() { in.prefer = "archive" })}}
	case 3:
		for _, d := range []int{7, 14, 30, 60} {
			o := option{label: fmt.Sprintf("After %d quiet days", d), pick: next(func() { in.idle = d })}
			if d == 14 {
				o.tag = "recommended"
			}
			opts = append(opts, o)
		}
		return "When is a project idle?", "Only folders you set to “archive when idle” are ever packed away.", opts
	case 4:
		return "Look after your folders in the background?", "It acts only on folders you made a choice for, and never while they are in use.", []option{
			{label: "Yes, add a scheduled job", tag: "recommended", note: "compresses new files, packs idle folders, mounts compressed ones after a restart", pick: next(func() { in.background = true })},
			{label: "No, only when I open cachezip", note: "you will be reminded where that matters", pick: next(func() { in.background = false })}}
	case 5:
		text := "This gives them a short skill file. They still ask before moving or deleting anything."
		for _, a := range in.agents {
			opts = append(opts, option{label: check(in.teach[a.Key]) + a.Name, pick: func() { in.teach[a.Key] = !in.teach[a.Key] }})
			if a.Edited {
				opts[len(opts)-1].blocked = "you changed its skill, so it stays as it is"
			}
		}
		return "Let your AI agents help?", text, append(opts, option{label: "Continue", pick: next(func() {})})
	case 6:
		for _, c := range accents {
			opts = append(opts, option{label: strings.ToUpper(c[:1]) + c[1:], pick: next(func() { in.accent = c })})
		}
		return "Pick a colour", "It comes from your terminal's own theme.", opts
	}
	job := "The background job stays off."
	if in.background {
		job = fmt.Sprintf("A background job is added to your account; it runs every %d minutes.", m.conf.EveryMinutes)
	}
	return "Ready", job + " Everything can be changed under Settings.", []option{{label: "Start looking", pick: func() { m.endIntro(true) }}}
}

func (m *model) drawIntro(c *term.Canvas) {
	in := m.intro
	acc := m.accent()
	c.Box(0, 0, m.w, m.h, faint)
	c.Put(2, 0, 12, " CacheZip ", acc)
	title, text, opts := m.introPage()
	w := min(70, m.w-6)
	x := (m.w - w) / 2
	lines := term.Wrap(text, w-2)
	lines = lines[:min(len(lines), max(1, m.h-7-min(len(opts), 3)))]
	need := len(opts)
	for _, o := range opts {
		if o.note != "" {
			need++
		}
	}
	if m.h > 30 {
		need += len(opts) - 1
	}
	art := 0
	if in.step == 0 && m.h >= 22 {
		art = 9
	}
	h := art + 2 + len(lines) + 1 + need
	y := max(2, (m.h-h)/2)
	center := func(y int, s string, st term.Style) { c.Put((m.w-term.Width(s))/2, y, w+4, s, st) }
	if art > 0 {
		m.drawSqueeze(c, y)
		y += art
	}
	if in.step > 0 && in.step <= introAsks {
		// Progress, and a way back to any earlier question.
		px := m.w/2 - introAsks*2
		for i := 1; i <= introAsks; i++ {
			mark, st := "━━━", faint
			if i <= in.step {
				st = acc
			}
			c.Put(px, max(1, y-2), 3, mark, st)
			if i < in.step {
				m.hit(px, max(1, y-2), 3, 1, func() { m.introGo(i) })
			}
			px += 4
		}
	}
	center(y, term.Head(title, m.w-4), term.Style{Bold: true})
	for i, l := range lines {
		center(y+1+i, l, faint)
	}
	in.cur = max(0, min(in.cur, len(opts)-1))
	y += len(lines) + 2
	m.drawOptions(c, x, y, w, min(need, m.h-2-y), opts, in.cur, true)
	hints := []hint{{"↑ ↓", "Move", ""}, {"Enter", "Choose", "enter"}, {"Esc", "Back", "esc"}}
	if in.step == 0 {
		hints[2].label = "Skip"
	}
	total := 0
	for _, h := range hints {
		total += term.Width(h.key+h.label) + 4
	}
	hx := (m.w - total) / 2
	for _, h := range hints {
		n := term.Width(h.key+h.label) + 3
		at := c.Put(hx+1, m.h-2, n, h.key, bold)
		c.Put(at+1, m.h-2, n, h.label, faint)
		if h.send != "" {
			m.hit(hx, m.h-2, n, 1, func() { m.key(h.send) })
		}
		hx += n + 1
	}
}

// drawSqueeze presses a wide pile of blocks into a small solid one.
func (m *model) drawSqueeze(c *term.Canvas, y int) {
	f := squeezeFrames
	if m.conf.Animations {
		f = min(m.frame, squeezeFrames)
	}
	acc := m.accent()
	wide := min(52, m.w-14)
	// Ease out: quick at first, then settling.
	t := float64(f) / squeezeFrames
	t = 1 - (1-t)*(1-t)
	w := wide - int(t*float64(wide-14))
	x := (m.w - w) / 2
	fill := []rune("░▒▓█")[min(3, int(t*3.99))]
	for j := range 5 {
		if j == 2 && f >= squeezeFrames {
			label := " cachezip "
			side := (w - len(label)) / 2
			c.Put(x, y+j, side, strings.Repeat(string(fill), side), acc)
			c.Put(x+side, y+j, len(label), label, acc)
			c.Put(x+side+len(label), y+j, side, strings.Repeat(string(fill), side), acc)
			continue
		}
		c.Put(x, y+j, w, strings.Repeat(string(fill), w), acc)
	}
	if f < squeezeFrames {
		c.Put(x-4, y+2, 3, "━━▶", plain)
		c.Put(x+w+1, y+2, 3, "◀━━", plain)
	} else {
		note := "same files, less disk"
		c.Put((m.w-len(note))/2, y+6, 40, note, faint)
	}
}
