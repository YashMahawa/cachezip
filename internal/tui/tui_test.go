package tui

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/YashMahawa/cachezip/internal/engine"
	"github.com/YashMahawa/cachezip/internal/term"
)

func sample(t *testing.T) *model {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "code"), 0o755)
	m := newModel(engine.Env{Home: home, ConfigDir: home + "/c", StateDir: home + "/s"})
	m.async = func(func() func()) {} // no background work in tests
	m.compressor = func(string) (string, error) { return "", errors.New("no compression here") }
	m.offered = func(string) bool { return false }
	item := func(path string, size int64, proof string) engine.Item {
		return engine.Item{Cache: engine.Cache{Path: home + path, Kind: "cargo-target", Proof: proof}, Size: size, Saving: size / 2, Usage: "old", LastActive: time.Now()}
	}
	m.items = []engine.Item{item("/a/very/long/path/that/goes/on/and/on/target", 5<<30, "cargo output"), item("/b/node_modules", 9<<20, ""), item("/c/target", 8<<20, "cargo output")}
	m.sugg = []engine.Suggestion{{ID: "1", Kind: "docker-image", Path: "builder:v1", Size: 1 << 30, Why: "no container uses it", Risk: "check first", Actions: []string{"compress", "delete"}},
		{ID: "2", Kind: "old-version", Path: home + "/x", Size: 1 << 20, Why: "older", Risk: "check first", Actions: []string{"delete"}}}
	m.looked = true
	m.w, m.h = 120, 40
	return m
}

func press(m *model, keys ...string) {
	for _, k := range keys {
		m.render()
		m.handle(term.Event{Key: k})
	}
}

func text(m *model) string { return m.render().Text() }

// at finds text on screen, in cells.
func at(t *testing.T, m *model, s string) (int, int) {
	s = filepath.FromSlash(s)
	t.Helper()
	for y, l := range strings.Split(text(m), "\n") {
		if i := strings.Index(l, s); i >= 0 {
			return term.Width(l[:i]), y
		}
	}
	t.Fatalf("%q is not on screen:\n%s", s, text(m))
	return 0, 0
}

func click(t *testing.T, m *model, s string) {
	t.Helper()
	x, y := at(t, m, s)
	m.handle(term.Event{Key: "click", X: x, Y: y})
	m.handle(term.Event{Key: "release", X: x, Y: y})
}

func pickAction(t *testing.T, m *model, id string) {
	t.Helper()
	for _, a := range m.actions() {
		if a.id == id {
			m.choose(a)
			return
		}
	}
	t.Fatal("no action", id)
}

func TestEveryScreenAtEverySize(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {40, 10}, {60, 16}, {80, 24}, {94, 42}, {120, 30}, {220, 60}} {
		for _, keys := range [][]string{nil, {"enter"}, {"?"}, {","}, {"2"}, {"2", "enter"}, {"3"}, {"3", "enter"}, {"a"}, {"/", "z", "z"}, {",", "enter"}} {
			m := sample(t)
			m.w, m.h = size[0], size[1]
			press(m, keys...)
			text(m)
		}
		if size[0] < 40 {
			continue
		}
		// Whatever the size, a review shows both answers and starts on No.
		for _, id := range []string{"archive", "idle", "clean"} {
			m := sample(t)
			m.w, m.h = size[0], size[1]
			press(m, "a")
			pickAction(t, m, id)
			d := m.dialog[0]
			if !d.options()[d.cur].safe {
				t.Fatal("does not start on No")
			}
			if s := text(m); !strings.Contains(s, "No, go back") {
				t.Errorf("%v %s: No is not visible\n%s", size, id, s)
			}
		}
		m := sample(t)
		m.w, m.h = size[0], size[1]
		m.startIntro()
		for step := range introAsks + 2 {
			m.introGo(step)
			_, _, opts := m.introPage()
			if s := text(m); !strings.Contains(s, strings.Fields(opts[m.intro.cur].label)[0]) {
				t.Errorf("%v step %d: the current answer is not visible\n%s", size, step, s)
			}
		}
	}
}

func TestReviewDefaultsToNo(t *testing.T) {
	m := sample(t)
	pickAction(t, m, "clean")
	press(m, "enter")
	if m.working != "" || len(m.dialog) != 0 {
		t.Fatal("Enter on the review must not delete")
	}
	pickAction(t, m, "clean")
	press(m, "y")
	if m.working != "Deleting" {
		t.Fatal("y confirms", m.working)
	}
}

func TestBlockedActions(t *testing.T) {
	m := sample(t)
	pickAction(t, m, "compress")
	if len(m.dialog) != 0 || !strings.Contains(text(m), "no compression here") {
		t.Fatal("a blocked action must say why")
	}
	m.message = ""
	click(t, m, "Keep compressed")
	if len(m.dialog) != 0 || !strings.Contains(m.message, "no compression here") {
		t.Fatal("clicking a blocked action must say why too")
	}
	m.cur[0] = 1 // unproven
	pickAction(t, m, "clean")
	if len(m.dialog) != 0 {
		t.Fatal("offered to delete an unproven folder")
	}
}

func TestSelectingMany(t *testing.T) {
	m := sample(t)
	// Drag down the boxes.
	x, y := at(t, m, "[ ] on/target")
	m.handle(term.Event{Key: "click", X: x + 1, Y: y})
	for ; y < 25; y++ {
		m.render()
		m.handle(term.Event{Key: "drag", X: x + 1, Y: y})
	}
	m.handle(term.Event{Key: "release"})
	if len(m.ticked) != 3 {
		t.Fatal("dragged over", len(m.ticked), text(m))
	}
	// Deleting three when one is unproven offers the other two, and says so.
	if !strings.Contains(text(m), "2 of the 3") {
		t.Fatal(text(m))
	}
	pickAction(t, m, "clean")
	if s := text(m); !strings.Contains(s, "2 items") || !strings.Contains(s, "Yes, delete (2)") || strings.Contains(s, "9.0 MB  b/node") {
		t.Fatal(s)
	}
	press(m, "esc", "esc")
	if len(m.ticked) != 0 {
		t.Fatal("esc unticks")
	}
	press(m, " ", "shift+down")
	if len(m.ticked) != 3 {
		t.Fatal("shift+down ticks", m.ticked)
	}
	press(m, "a")
	if len(m.ticked) != 0 {
		t.Fatal("a clears when all are selected", m.ticked)
	}
}

func TestMouse(t *testing.T) {
	m := sample(t)
	m.bg, m.fg, m.colours = 0x202020, 0xffffff, 2
	before := m.render()
	x, y := at(t, m, "b/node_modules")
	m.handle(term.Event{Key: "hover", X: x, Y: y})
	after := m.render()
	if reflect.DeepEqual(before, after) || before.Text() != after.Text() || m.cur[0] != 0 {
		t.Fatal("hover should only highlight")
	}
	click(t, m, "b/node_modules")
	if m.cur[0] != 1 {
		t.Fatal("click selects")
	}
	click(t, m, "Archive now")
	if len(m.dialog) != 1 || !strings.Contains(text(m), "not proven rebuildable") {
		t.Fatal("click acts", text(m))
	}
	click(t, m, "No, go back")
	click(t, m, "Can free")
	if m.conf.Sort != "saving" {
		t.Fatal("a column head sorts")
	}
	click(t, m, "Settings")
	click(t, m, " 30 ")
	if m.conf.IdleDays != 30 || !strings.Contains(text(m), "Idle after") {
		t.Fatal("a setting changes on click", m.conf.IdleDays)
	}
}

func TestFilter(t *testing.T) {
	m := sample(t)
	press(m, "/", "n", "o", "d", "e", "enter")
	if len(m.rows()) != 1 {
		t.Fatal(len(m.rows()))
	}
	press(m, "esc")
	if len(m.rows()) != 3 {
		t.Fatal("esc clears")
	}
}

func TestQuestionsBeforehand(t *testing.T) {
	m := sample(t)
	pickAction(t, m, "idle")
	if s := text(m); !strings.Contains(s, "[x] Let the background job") {
		t.Fatal(s)
	}
	press(m, "up", " ")
	if s := text(m); !strings.Contains(s, "[ ] Let the background job") || !strings.Contains(s, "nothing will ever be archived") {
		t.Fatal(s)
	}
	press(m, "y")
	if m.env.ScheduleInstalled() || m.working != "Saving" {
		t.Fatal("installed against the answer")
	}
	m = sample(t)
	m.offered = func(string) bool { return true }
	pickAction(t, m, "archive")
	if !strings.Contains(text(m), "[x] Free space as it goes") {
		t.Fatal(text(m))
	}
}

func TestIntro(t *testing.T) {
	m := sample(t)
	m.startIntro()
	press(m, "enter")
	click(t, m, "~/code")
	click(t, m, "Continue")
	press(m, "down", "enter") // keep compressed
	press(m, "down", "enter") // 14 -> 30 days
	press(m, "down", "enter") // no background job
	click(t, m, "Codex")      // not the others
	click(t, m, "Continue")
	press(m, "down", "enter") // green
	if !strings.Contains(text(m), "The background job stays off") {
		t.Fatal(text(m))
	}
	if c, _ := m.env.Load(); c.Onboarded || c.Accent != "cyan" {
		t.Fatal("written before the end")
	}
	press(m, "enter")
	c, _ := m.env.Load()
	if !c.Onboarded || c.IdleDays != 30 || c.Prefer != "compress" || c.Accent != "green" || len(c.Roots) != 1 || len(c.Skills) != 1 || c.Skills["codex"] == "" || filepath.Base(c.Roots[0]) != "code" || m.env.ScheduleInstalled() {
		t.Fatalf("%+v", c)
	}
	m = sample(t)
	m.startIntro()
	press(m, "esc")
	if c, _ := m.env.Load(); m.intro != nil || !c.Onboarded || c.Roots[0] != m.env.Home || m.env.ScheduleInstalled() {
		t.Fatalf("%+v", c)
	}
}

func TestBackgroundSettingAsks(t *testing.T) {
	m := sample(t)
	press(m, ",")
	for i, s := range m.settingRows() {
		if s.Key == "background" {
			m.cur[tabSettings] = i
		}
	}
	press(m, "right")
	if len(m.dialog) != 1 {
		t.Fatal("no question")
	}
	press(m, "enter")
	if m.env.ScheduleInstalled() {
		t.Fatal("Enter means no")
	}
}

func TestCompressedPage(t *testing.T) {
	m := sample(t)
	m.items[0].Archived, m.items[0].Size, m.items[0].Logical, m.items[0].Unpacked = true, 1<<30, 3<<30, 3<<30
	m.images = []engine.Unpack{{Path: "app:v1", ID: "img", How: "docker", Now: 1 << 30, Unpacked: 900 << 30, Needs: 901 << 30, Free: 10 << 30, Why: "needs 901.0 GB free, 891.0 GB more than there is"}}
	m.plans = map[string]*engine.Unpack{m.items[0].Path: {Path: m.items[0].Path, How: "archive", Now: 1 << 30, Unpacked: 3 << 30, Needs: 4 << 30, Free: 10 << 30, FreeAfter: 8 << 30, Fits: true}}
	press(m, "2")
	s := text(m)
	for _, want := range []string{"Compressed 2", "app:v1", "no room", "fits", "8.0 GB", "room to decompress 1 of these 2", "leaves 8.0 GB free"} {
		if !strings.Contains(s, want) {
			t.Errorf("lacks %q\n%s", want, s)
		}
	}
	if strings.Contains(s, "b/node_modules") {
		t.Error("lists a plain folder")
	}
	press(m, "enter", "enter")
	if len(m.dialog) != 1 || !strings.Contains(text(m), "Checking that no build") {
		t.Fatal(text(m))
	}
	press(m, "enter")
	if len(m.dialog) != 0 || m.working != "" {
		t.Fatal("the default must be No")
	}
	press(m, "esc", "down")
	pickAction(t, m, "restore")
	if len(m.dialog) != 0 || !strings.Contains(m.message, "needs 901.0 GB") {
		t.Fatal("offered what does not fit:", m.message)
	}
	press(m, "a")
	pickAction(t, m, "restore")
	if a := text(m); !strings.Contains(a, "Decompress") {
		t.Fatal(a)
	}
	for _, size := range [][2]int{{40, 10}, {60, 16}, {80, 24}, {200, 50}} {
		m.w, m.h = size[0], size[1]
		text(m)
		m.dialog = nil
		text(m)
	}
}

func TestTeachAgents(t *testing.T) {
	m := sample(t)
	os.MkdirAll(filepath.Join(m.env.Home, ".claude"), 0o755)
	press(m, ",")
	m.editList("agents")
	click(t, m, "All agents found here")
	skill := filepath.Join(m.env.Home, ".claude", "skills", "cachezip", "SKILL.md")
	if _, err := os.Stat(skill); err != nil || !strings.Contains(text(m), "[x] Claude Code") {
		t.Fatal(err, text(m))
	}
	click(t, m, "Claude Code")
	if _, err := os.Stat(skill); err == nil {
		t.Fatal("still there")
	}
	press(m, "esc")
	if !strings.Contains(text(m), "Taught to use CacheZip") {
		t.Fatal(text(m))
	}
}
