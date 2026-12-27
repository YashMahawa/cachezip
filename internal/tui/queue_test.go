package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/YashMahawa/cachezip/internal/engine"
	"github.com/YashMahawa/cachezip/internal/term"
)

// byHand collects background work so a test can run it step by step.
func byHand(m *model) func() bool {
	var work []func() func()
	m.async = func(f func() func()) { work = append(work, f) }
	return func() bool {
		if len(work) == 0 {
			return false
		}
		f := work[0]
		work = work[1:]
		f()()
		return true
	}
}

func fake(id string, err error) *task {
	return &task{rows: []string{id}, verb: "Archiving", name: id, work: func(_ context.Context, p *engine.Progress) (int64, string, error) {
		return 1 << 30, "Packed", err
	}}
}

func TestQueue(t *testing.T) {
	m := sample(t)
	step := byHand(m)
	a, b, c := m.items[0].Path, m.items[1].Path, m.items[2].Path
	m.enqueue(fake(a, nil), fake(b, errors.New("busy: a build is running")))
	if s := text(m); !strings.Contains(s, "working") || !strings.Contains(s, "queued") || !strings.Contains(s, "1 of 2") {
		t.Fatal("each row should show how its work is going\n" + s)
	}
	// The list stays usable, and more can be added meanwhile.
	press(m, "down", "down", " ")
	if len(m.ticked) != 1 {
		t.Fatal("cannot select while working")
	}
	clear(m.ticked)
	m.enqueue(fake(c, nil))
	if len(m.queue) != 3 || m.taskOf(c).state != waiting {
		t.Fatal("not queued")
	}
	m.cur[0] = 2
	if l := m.actions(); len(l) != 1 || l[0].id != "drop" {
		t.Fatalf("%+v", l)
	}
	step()
	if s := text(m); !strings.Contains(s, "✓ done") || !strings.Contains(s, "freed 1.0 GB") {
		t.Fatal(s)
	}
	step()
	step()
	if m.working != "" || !strings.Contains(m.message, "2 done, freed") || !strings.Contains(m.message, "1 in use") || m.failed {
		t.Fatal(m.message)
	}
	if s := text(m); !strings.Contains(s, "in use") {
		t.Fatal(s)
	}
}

func TestStopping(t *testing.T) {
	m := sample(t)
	step := byHand(m)
	first := &task{rows: []string{m.items[0].Path}, verb: "Archiving", name: "x", work: func(ctx context.Context, _ *engine.Progress) (int64, string, error) {
		return 0, "", ctx.Err()
	}}
	m.enqueue(first, fake(m.items[1].Path, nil))
	press(m, "esc", "enter")
	if m.waitingCount() != 1 || len(m.dialog) != 0 {
		t.Fatal("Enter must keep going")
	}
	press(m, "esc")
	click(t, m, "Stop now")
	step()
	if m.working != "" || first.state != stopped || m.queue[1].state != stopped || !strings.Contains(m.message, "2 stopped") {
		t.Fatal(first.state, m.message)
	}
	// Leaving waits for the task to put things back.
	m.enqueue(fake(m.items[0].Path, nil))
	press(m, "ctrl+c")
	if m.quit {
		t.Fatal("left in the middle")
	}
	for step() {
	}
	if !m.quit {
		t.Fatal("did not leave")
	}
}

func TestSelectByDragging(t *testing.T) {
	m := sample(t)
	x, y := at(t, m, "[ ] on/target")
	x += 8
	_, last := at(t, m, "[ ] c/target")
	m.handle(term.Event{Key: "click", X: x, Y: y})
	m.render()
	m.handle(term.Event{Key: "drag", X: x, Y: last}) // fast: skips the row between
	m.handle(term.Event{Key: "release"})
	if len(m.ticked) != 3 {
		t.Fatal(m.ticked)
	}
	m = sample(t)
	hx, hy := at(t, m, "Folder")
	m.handle(term.Event{Key: "click", X: hx - 3, Y: hy})
	if len(m.ticked) != 3 {
		t.Fatal("the box in the head selects all", m.ticked)
	}
}

func TestFreeSpace(t *testing.T) {
	m := sample(t)
	if err := m.env.Set("prefer", "", "archive"); err != nil {
		t.Fatal(err)
	}
	m.reload()
	m.items[2].Usage = "active"
	press(m, "f")
	s := text(m)
	// The unproven folder is never part of it, and nothing starts by itself.
	if !strings.Contains(s, "Free about 2.5 GB") || !strings.Contains(s, "[ ] Archive 1 more folder later") || strings.Contains(s, "archive          b/node") {
		t.Fatal(s)
	}
	press(m, "enter")
	if m.working != "" || len(m.queue) != 0 {
		t.Fatal("Enter means no")
	}
	press(m, "f", "y")
	if len(m.queue) != 1 || m.queue[0].action != "archive" || m.working != "Archiving" || m.env.ScheduleInstalled() {
		t.Fatal(fmt.Sprint(len(m.queue)), m.working)
	}
	for _, size := range [][2]int{{40, 10}, {60, 16}, {80, 24}, {120, 30}} {
		m.w, m.h = size[0], size[1]
		text(m)
		press(m, "f")
		text(m)
		m.dialog = nil
	}
}
