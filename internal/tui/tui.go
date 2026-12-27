// Package tui is the interactive front end.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/YashMahawa/cachezip/internal/engine"
	"github.com/YashMahawa/cachezip/internal/term"
)

const (
	tabCaches = iota
	tabCompressed
	tabSuggestions
	tabSettings
	tabCount
)

type model struct {
	env      engine.Env
	conf     engine.Config
	settings []engine.Setting
	free     int64 // on the disk that holds home
	items    []engine.Item
	sugg     []engine.Suggestion
	images   []engine.Unpack           // archived Docker images
	plans    map[string]*engine.Unpack // what decompressing takes, by path; nil if not compressed

	w, h   int
	tab    int
	cur    [tabCount]int
	top    [tabCount]int // first row shown
	ticked map[string]bool
	focus  bool // the action list has the keys, not the table
	act    int  // cursor in the action list; -1 means the suggested one
	filter string
	typing bool
	dialog []*dialog
	intro  *intro

	mx, my   int    // mouse, or -1
	pressed  string // the row the button went down on
	painting bool   // ticking rows by dragging
	paint    bool
	lastDrag string
	hits     []hit // of the last frame
	bg, fg   uint32
	colours  int // how many of the two the terminal has reported

	next func(context.Context, func(string)) ([]engine.Item, error) // to run after this scan

	scanning, looking, looked bool
	queue                     []*task
	working                   string // what the running task does, or ""
	progress                  atomic.Value
	message                   string
	failed, quit, quitting    bool
	frame                     int

	async   func(func() func()) // run off the screen loop, apply the result on it
	results chan func()
	methods map[string]method // how each folder can be compressed
	// Replaceable in tests.
	compressor func(string) (string, error)
	offered    func(string) bool
}

type method struct {
	name, blocked string
}

func newModel(env engine.Env) *model {
	m := &model{env: env, w: 80, h: 24, mx: -1, my: -1, act: -1, ticked: map[string]bool{}, results: make(chan func(), 16),
		compressor: engine.CanCompress, offered: engine.InPlaceArchiveOffered}
	m.async = func(work func() func()) {
		go func() { m.results <- work() }()
	}
	m.reload()
	m.items, _ = env.Cached()
	m.resort()
	return m
}

func (m *model) reload() {
	conf, err := m.env.Load()
	if err != nil {
		m.fail(err)
	}
	m.conf = conf
	m.settings, _ = m.env.Settings()
	m.free = engine.FreeSpace(m.env.Home)
	m.methods = map[string]method{}
	m.plans = map[string]*engine.Unpack{}
}

func (m *model) plan(it engine.Item) *engine.Unpack {
	p, ok := m.plans[it.Path]
	if !ok {
		if u, yes := m.env.Unpacking(it); yes {
			p = &u
		}
		m.plans[it.Path] = p
	}
	return p
}

func (m *model) method(path string) method {
	v, ok := m.methods[path]
	if !ok {
		name, err := m.compressor(path)
		v.name = name
		if err != nil {
			v.blocked = err.Error()
			if errors.Is(err, os.ErrNotExist) {
				v.blocked = "it just changed; looking again"
			}
		}
		m.methods[path] = v
	}
	return v
}

func (m *model) fail(err error) { m.message, m.failed = engine.Summary(err), true }
func (m *model) say(s string)   { m.message, m.failed = s, false }

// Run opens the interface, with the introduction on first use.
func Run(env engine.Env) error {
	env.RefreshSkills()
	m := newModel(env)
	if !m.conf.Onboarded {
		m.startIntro()
	} else {
		m.scan()
	}
	return m.loop()
}

// Setup shows the introduction again.
func Setup(env engine.Env) error {
	m := newModel(env)
	m.startIntro()
	return m.loop()
}

func (m *model) loop() error {
	t, err := term.Open()
	if err != nil {
		return fmt.Errorf("the TUI needs a terminal (try cachezip help): %w", err)
	}
	defer t.Close()
	tick := time.NewTicker(90 * time.Millisecond)
	defer tick.Stop()
	for !m.quit {
		m.w, m.h = t.Size()
		t.Draw(m.render())
		// The timer is only listened to while something moves, so idle costs nothing.
		var moving <-chan time.Time
		if m.animating() {
			moving = tick.C
		}
		select {
		case e := <-t.Events:
			m.handle(e)
			// Mouse movement comes in bursts; one frame is enough for all of it.
			for range len(t.Events) {
				if e := <-t.Events; e.Key == "hover" {
					m.mx, m.my = e.X, e.Y
				} else {
					m.render() // so a click lands on what is there now
					m.handle(e)
				}
			}
		case apply := <-m.results:
			apply()
		case <-moving:
			m.frame++
		}
	}
	return nil
}

func (m *model) animating() bool {
	if !m.conf.Animations {
		return false
	}
	if m.intro != nil {
		return m.intro.step == 0 && m.frame < squeezeFrames
	}
	return m.scanning || m.looking || m.working != ""
}

// ---- data

// row is one line of either table.
type row struct {
	id, path string
	size     int64
	free     int64 // what acting on it could give back
	used     string
	state    string
	item     *engine.Item
	sugg     *engine.Suggestion
	plan     *engine.Unpack // when compressed
}

func (m *model) rows() []row {
	var out []row
	match := func(s string) bool {
		return m.filter == "" || strings.Contains(strings.ToLower(s), strings.ToLower(m.filter))
	}
	switch m.tab {
	case tabCaches:
		for i := range m.items {
			it := &m.items[i]
			if match(it.Path + " " + it.Kind) {
				out = append(out, row{id: it.Path, path: it.Path, size: it.Size, free: it.Saving, used: ago(it.LastActive), state: state(*it), item: it, plan: m.plan(*it)})
			}
		}
	case tabCompressed:
		for i := range m.items {
			it := &m.items[i]
			if p := m.plan(*it); p != nil && match(it.Path+" "+it.Kind) {
				out = append(out, row{id: it.Path, path: it.Path, size: it.Size, used: ago(it.LastActive), state: room(p), item: it, plan: p})
			}
		}
		for i := range m.images {
			if p := &m.images[i]; match(p.Path) {
				out = append(out, row{id: p.ID, path: p.Path, size: p.Now, state: room(p), plan: p,
					sugg: &engine.Suggestion{ID: p.ID, Kind: "docker-archived", Path: p.Path, Size: p.Now, Why: "Docker image kept as an archive", Actions: []string{"restore"}}})
			}
		}
	case tabSuggestions:
		for i := range m.sugg {
			s := &m.sugg[i]
			if match(s.Path + " " + s.Kind) {
				out = append(out, row{id: s.ID, path: s.Path, size: s.Size, free: s.Size, used: kinds[s.Kind], state: s.Risk, sugg: s})
			}
		}
	}
	return out
}

var kinds = map[string]string{
	"old-build-state": "old build", "stale-build": "stale build", "duplicate-cache": "duplicate", "old-version": "old version",
	"leftover": "leftover", "old-archive": "old archive", "docker-image": "Docker image", "docker-container": "container", "docker-build-cache": "Docker cache", "docker-archived": "packed image",
}

// room says whether decompressing is possible, in a word.
func room(p *engine.Unpack) string {
	switch {
	case p.Fits && p.Tight:
		return "tight"
	case p.Fits:
		return "fits"
	case p.Free < p.Needs:
		return "no room"
	}
	return "not possible"
}

func state(it engine.Item) string {
	switch {
	case it.Archived:
		return "archived"
	case it.Live != nil && !it.Live.Mounted:
		return "not mounted"
	case it.Live != nil, it.Mode == engine.ModeCompress:
		return "compressed"
	case it.Mode == engine.ModeArchive:
		return "when idle"
	case it.Mode == engine.ModeLeave:
		return "left alone"
	}
	return "–"
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "–"
	}
	switch d := int(time.Since(t).Hours() / 24); {
	case d < 1:
		return "today"
	case d < 2:
		return "yesterday"
	case d < 14:
		return fmt.Sprintf("%d days", d)
	case d < 60:
		return fmt.Sprintf("%d weeks", d/7)
	case d < 730:
		return fmt.Sprintf("%d months", d/30)
	default:
		return fmt.Sprintf("%d years", d/365)
	}
}

// targets are the ticked rows, or else the one under the cursor.
func (m *model) targets() []row {
	rows := m.rows()
	var out []row
	for _, r := range rows {
		if m.ticked[r.id] {
			out = append(out, r)
		}
	}
	if len(out) == 0 && m.cur[m.tab] < len(rows) {
		out = rows[m.cur[m.tab] : m.cur[m.tab]+1]
	}
	return out
}

func (m *model) resort() {
	sort.SliceStable(m.items, func(i, j int) bool {
		a, b := m.items[i], m.items[j]
		switch m.conf.Sort {
		case "saving":
			return a.Saving > b.Saving
		case "oldest":
			return a.LastActive.Before(b.LastActive)
		}
		return a.Size > b.Size
	})
}

func (m *model) sortBy(key string) {
	if err := m.env.Set("sort", "", key); err != nil {
		m.fail(err)
		return
	}
	m.keepCursor(func() { m.reload(); m.resort() })
}

// keepCursor leaves the cursor on the same row while the list changes under it.
func (m *model) keepCursor(change func()) {
	id := ""
	if r := m.rows(); m.cur[m.tab] < len(r) {
		id = r[m.cur[m.tab]].id
	}
	change()
	if i := slices.IndexFunc(m.rows(), func(r row) bool { return r.id == id }); i >= 0 {
		m.cur[m.tab] = i
	}
}

func (m *model) scan()   { m.find(m.env.Scan) }
func (m *model) rescan() { m.find(m.env.Rescan) }

func (m *model) find(scan func(context.Context, func(string)) ([]engine.Item, error)) {
	if m.scanning { // that one may have passed what just changed
		m.next = scan
		return
	}
	m.scanning = true
	env := m.env
	idle := m.working == ""
	m.async(func() func() {
		var mountErr error
		if idle { // otherwise it would only wait for the running task
			if _, mountErr = env.MountAll(context.Background()); engine.IsLocked(mountErr) {
				mountErr = nil
			}
		}
		items, err := scan(context.Background(), func(p string) { m.progress.Store(p) })
		images := env.PackedImages()
		return func() {
			m.scanning, m.images = false, images
			if err = errors.Join(err, mountErr); err != nil {
				m.fail(err)
			}
			// A folder being worked on may be missing for a moment. The list is
			// brought up to date once the queue is through.
			if items != nil && m.working == "" {
				m.keepCursor(func() { m.items = items; m.resort() })
			}
			m.reload()
			if next := m.next; next != nil {
				m.next = nil
				m.find(next)
			}
		}
	})
}

func (m *model) look() {
	if m.looking {
		return
	}
	m.looking = true
	env := m.env
	m.async(func() func() {
		list, err := env.Suggest(context.Background())
		return func() {
			m.looking, m.looked = false, true
			if err != nil {
				m.fail(err)
				return
			}
			m.keepCursor(func() { m.sugg = list })
		}
	})
}

// ---- input

func (m *model) handle(e term.Event) {
	switch e.Key {
	case "resize":
	case "fg", "bg":
		if e.Key == "fg" {
			m.fg = e.RGB
		} else {
			m.bg = e.RGB
		}
		m.colours++
	case "ctrl+c":
		if m.working != "" { // let the task unwind safely first
			m.halt(true)
			m.quitting = true
			return
		}
		m.quit = true
	case "hover", "drag", "click", "rclick", "release":
		m.mouse(e)
	default:
		m.key(e.Key)
	}
}

// under is the topmost thing at the mouse.
func (m *model) under() *hit {
	for i := len(m.hits) - 1; i >= 0; i-- {
		h := &m.hits[i]
		if m.mx >= h.x && m.mx < h.x+h.w && m.my >= h.y && m.my < h.y+h.h {
			return h
		}
	}
	return nil
}

func (m *model) mouse(e term.Event) {
	m.mx, m.my = e.X, e.Y
	h := m.under()
	switch e.Key {
	case "release":
		m.painting, m.pressed = false, ""
	case "drag":
		if h == nil || h.row == "" || m.pressed == "" {
			return
		}
		if !m.painting && h.row != m.pressed { // dragging from anywhere in a row selects
			m.painting, m.paint, m.lastDrag = true, true, m.pressed
			m.focus = false
		}
		if m.painting {
			m.tickRange(m.lastDrag, h.row, m.paint)
			m.lastDrag = h.row
		}
	case "rclick":
		if h != nil && h.row != "" {
			m.tick(h.row, !m.ticked[h.row])
		}
	case "click":
		m.pressed = ""
		if h == nil || h.do == nil {
			return
		}
		m.pressed = h.row
		if h.box { // start of a possible drag over several boxes
			m.painting, m.paint, m.lastDrag = true, !m.ticked[h.row], h.row
		}
		h.do()
	}
}

func (m *model) tick(id string, on bool) {
	if on {
		m.ticked[id] = true
	} else {
		delete(m.ticked, id)
	}
	m.act = -1
}

// tickRange covers rows the mouse skipped when it moved fast.
func (m *model) tickRange(from, to string, on bool) {
	rows := m.rows()
	at := func(id string) int { return slices.IndexFunc(rows, func(r row) bool { return r.id == id }) }
	a, b := at(from), at(to)
	if a < 0 || b < 0 {
		return
	}
	for _, r := range rows[min(a, b) : max(a, b)+1] {
		m.tick(r.id, on)
	}
}

func (m *model) tickAll() {
	rows := m.rows()
	all := !slices.ContainsFunc(rows, func(r row) bool { return !m.ticked[r.id] })
	for _, r := range rows {
		m.tick(r.id, !all)
	}
}

func (m *model) key(k string) {
	wheel := false
	switch k {
	case "wheelup":
		k, wheel = "up", true
	case "wheeldown":
		k, wheel = "down", true
	}
	switch {
	case len(m.dialog) > 0:
		m.dialogKey(k)
	case m.intro != nil:
		m.introKey(k)
	case m.typing:
		m.filterKey(k)
	case m.focus && !wheel:
		m.actionKey(k)
	default:
		m.listKey(k)
	}
}

func (m *model) filterKey(k string) {
	switch k {
	case "enter", "up", "down":
		m.typing = false
	case "esc":
		m.typing, m.filter = false, ""
	case "backspace":
		if r := []rune(m.filter); len(r) > 0 {
			m.filter = string(r[:len(r)-1])
		}
	default:
		if len([]rune(k)) == 1 {
			m.filter += k
		}
	}
	m.cur[m.tab] = 0
}

func (m *model) actionKey(k string) {
	list := m.actions()
	if len(list) == 0 {
		m.focus = false
		return
	}
	i := m.actionCursor(list)
	switch k {
	case "up", "k":
		m.act = (i + len(list) - 1) % len(list)
	case "down", "j":
		m.act = (i + 1) % len(list)
	case "enter", " ":
		m.choose(list[i])
	case "esc", "left", "h", "backspace":
		m.focus = false
	default:
		m.focus = false
		m.listKey(k)
	}
}

func (m *model) listKey(k string) {
	n := len(m.rows())
	if m.tab == tabSettings {
		n = len(m.settingRows())
	}
	move := func(to int) {
		m.cur[m.tab] = max(0, min(to, n-1))
		if len(m.ticked) == 0 {
			m.act = -1
		}
	}
	at := m.cur[m.tab]
	switch k {
	case "q":
		if m.working != "" {
			m.askStop()
			return
		}
		m.quit = true
	case "esc":
		switch {
		case len(m.ticked) > 0:
			clear(m.ticked)
		case m.filter != "":
			m.filter = ""
		case m.working != "":
			m.askStop()
		case m.tab != tabCaches:
			m.open(tabCaches)
		}
		m.message = ""
	case "up", "k":
		move(at - 1)
	case "down", "j":
		move(at + 1)
	case "shift+up", "shift+down":
		if r := m.rows(); at < len(r) {
			m.tick(r[at].id, true)
			move(at + map[string]int{"shift+up": -1, "shift+down": 1}[k])
			m.tick(r[m.cur[m.tab]].id, true)
		}
	case "pgup":
		move(at - 10)
	case "pgdown":
		move(at + 10)
	case "home", "g":
		move(0)
	case "end", "G":
		move(n - 1)
	case "tab":
		m.open((m.tab + 1) % tabCount)
	case "shift+tab":
		m.open((m.tab + tabCount - 1) % tabCount)
	case "1", "2", "3", "4":
		m.open(int(k[0] - '1'))
	case ",":
		m.open(tabSettings)
	case "?":
		m.help()
	case "u":
		m.applyModes()
	case "f":
		m.freeSpace()
	case "left", "right", "enter", " ", "h", "l":
		if m.tab == tabSettings {
			m.settingKey(k)
			return
		}
		if at >= n {
			return
		}
		if k == " " {
			id := m.rows()[at].id
			m.tick(id, !m.ticked[id])
			move(at + 1) // so holding Space goes down the list
		} else if k != "left" && k != "h" {
			m.focus = true
		}
	case "a", "/", "s", "r":
		if m.tab != tabSettings {
			m.listCommand(k)
		}
	}
}

func (m *model) listCommand(k string) {
	switch k {
	case "a":
		m.tickAll()
	case "/":
		m.typing = true
	case "s":
		if m.tab == tabCaches {
			m.sortBy(map[string]string{"size": "saving", "saving": "oldest"}[m.conf.Sort] + map[bool]string{true: "size"}[m.conf.Sort == "oldest"])
		}
	case "r":
		m.message = ""
		if m.working != "" {
			m.say("The list is brought up to date when the queue is through.")
		} else if m.tab == tabSuggestions {
			m.look()
		} else {
			m.rescan()
		}
	}
}

func (m *model) open(tab int) {
	if tab != m.tab {
		clear(m.ticked)
		m.tab, m.filter, m.typing, m.focus, m.act = tab, "", false, false, -1
	}
	if tab == tabSuggestions && !m.looked {
		m.look()
	}
}

func (m *model) name(path string) string {
	if rel, err := filepath.Rel(m.env.Home, path); err == nil && filepath.IsAbs(path) && filepath.IsLocal(rel) {
		if path = "~"; rel != "." {
			path += string(os.PathSeparator) + rel
		}
	}
	return term.Clean(path)
}

// short is the part of a path that tells it apart: the project and the folder.
func (m *model) short(path string) string {
	if !filepath.IsAbs(path) {
		return term.Clean(path)
	}
	dir, base := filepath.Split(filepath.Clean(path))
	if dir = filepath.Clean(dir); dir == m.env.Home || dir == filepath.Dir(dir) {
		return term.Clean(base)
	}
	return term.Clean(filepath.Join(filepath.Base(dir), base))
}
