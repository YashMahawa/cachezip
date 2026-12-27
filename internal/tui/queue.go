package tui

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/YashMahawa/cachezip/internal/engine"
)

// A task is one piece of work. Tasks wait in a queue and run one after another,
// while the list stays usable and more can be added.
type task struct {
	rows   []string // ids of the rows it is about
	verb   string   // "Archiving"
	name   string   // what is being worked on
	action string
	work   func(ctx context.Context, p *engine.Progress) (freed int64, text string, err error)

	state    int
	progress engine.Progress
	cancel   context.CancelFunc
	freed    int64
	text     string
	err      error
}

const (
	waiting = iota
	running
	done
	failed
	stopped
)

func (t *task) active() bool { return t.state == waiting || t.state == running }

// inUse is the ordinary reason for a refusal: nothing went wrong.
func (t *task) inUse() bool {
	return t.err != nil && (strings.HasPrefix(t.err.Error(), "busy:") || strings.HasPrefix(t.err.Error(), "stopped:"))
}

// taskOf is the latest task about a row.
func (m *model) taskOf(id string) *task {
	for i := len(m.queue) - 1; i >= 0; i-- {
		if slices.Contains(m.queue[i].rows, id) {
			return m.queue[i]
		}
	}
	return nil
}

func (m *model) busyRow(id string) bool {
	t := m.taskOf(id)
	return t != nil && t.active()
}

func (m *model) current() *task {
	if i := slices.IndexFunc(m.queue, func(t *task) bool { return t.state == running }); i >= 0 {
		return m.queue[i]
	}
	return nil
}

func (m *model) enqueue(tasks ...*task) {
	if m.working == "" { // a new batch: forget how the last one went
		m.queue = nil
	}
	m.message = ""
	m.queue = append(m.queue, tasks...)
	m.advance()
}

// advance starts the first waiting task, or wraps up when there is none.
func (m *model) advance() {
	if m.current() != nil {
		return
	}
	i := slices.IndexFunc(m.queue, func(t *task) bool { return t.state == waiting })
	if i < 0 {
		m.finish()
		return
	}
	t := m.queue[i]
	ctx, cancel := context.WithCancel(context.Background())
	t.state, t.cancel, m.working = running, cancel, t.verb
	m.async(func() func() {
		var freed int64
		var text string
		var err error
		for {
			freed, text, err = t.work(engine.WithProgress(ctx, &t.progress), &t.progress)
			if !engine.IsLocked(err) {
				break
			}
			// The background job, or another window, is at work. Its turn ends.
			t.progress.Begin("waiting for another cachezip", 0)
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case <-time.After(700 * time.Millisecond):
				continue
			}
			break
		}
		wasStopped := ctx.Err() != nil
		cancel()
		return func() {
			t.freed, t.text, t.err = freed, text, err
			switch {
			case err == nil:
				t.state = done
			case wasStopped:
				t.state = stopped
			default:
				t.state = failed
			}
			m.advance()
		}
	})
}

// finish sums up the batch and looks at the disk again.
func (m *model) finish() {
	if m.working == "" {
		return
	}
	m.working = ""
	var freed int64
	var errs []error
	ok, busy, halted := 0, 0, 0
	text := ""
	for _, t := range m.queue {
		freed += t.freed
		switch {
		case t.state == done:
			ok++
			text = t.text
		case t.state == stopped:
			halted++
		case t.inUse():
			busy++
			errs = append(errs, t.err)
		default:
			err := t.err
			if len(m.queue) > 1 {
				err = fmt.Errorf("%s: %w", t.name, err)
			}
			errs = append(errs, err)
		}
	}
	if len(m.queue) > 1 {
		text = fmt.Sprintf("%d done", ok)
		if freed > 0 {
			text += ", freed " + engine.Bytes(freed)
		}
		if busy > 0 {
			text += fmt.Sprintf(" · %d in use, left alone", busy)
		}
		if halted > 0 {
			text += fmt.Sprintf(" · %d stopped", halted)
		}
	} else if halted > 0 {
		text = "Stopped. Nothing was lost."
	}
	m.say(text)
	if wrong := len(errs); wrong > 0 && (len(m.queue) == 1 || wrong > busy) {
		if m.fail(errors.Join(errs...)); ok > 0 {
			m.message = text + " · " + m.message
		}
	}
	debug.FreeOSMemory() // a big archive's list of files should not linger
	m.reload()
	m.scan()
	if m.looked {
		m.look()
	}
	m.quit = m.quit || m.quitting
}

// halt takes out what waits and, if now, stops what runs. A stopped operation
// puts everything back first.
func (m *model) halt(now bool) {
	for _, t := range m.queue {
		if t.state == waiting {
			t.state = stopped
		}
	}
	if t := m.current(); t != nil && now {
		t.cancel()
	}
}

func (m *model) askStop() {
	t := m.current()
	if t == nil {
		return
	}
	d := &dialog{title: "Stop?", body: func() []line {
		return []line{{text: "Stopping is safe: what is half done is put back, and what is finished stays."}}
	}}
	d.options = func() []option {
		out := []option{{label: "Keep going", safe: true, pick: m.close}}
		if m.waitingCount() > 0 {
			out = append(out, option{label: "Stop after " + t.name, pick: func() { m.close(); m.halt(false) }})
		}
		return append(out, option{label: "Stop now", pick: func() { m.close(); m.halt(true) }})
	}
	m.show(d)
}

func (m *model) waitingCount() (n int) {
	for _, t := range m.queue {
		if t.state == waiting {
			n++
		}
	}
	return
}

// drop takes one row's task out of the queue, or stops it.
func (m *model) drop(id string) {
	switch t := m.taskOf(id); {
	case t == nil:
	case t.state == waiting:
		t.state = stopped
	case t.state == running:
		t.cancel()
	}
}

// status is a task in a few letters, for the list.
func (m *model) status(t *task) string {
	switch t.state {
	case waiting:
		return "queued"
	case running:
		if share, ok := t.progress.Share(); ok {
			return fmt.Sprintf("%s %d%%", m.spinner(), int(share*100))
		}
		return m.spinner() + " working"
	case done:
		return "✓ done"
	case stopped:
		return "stopped"
	}
	if t.inUse() {
		return "in use"
	}
	return "! failed"
}

// tasks turns a reviewed action into work, one task for each row.
func (m *model) tasks(env engine.Env, a action) []*task {
	if a.id == "delete" { // one look at the disk serves them all
		t := &task{verb: doing[a.id], action: a.id, name: plural(len(a.on), "item")}
		if len(a.on) == 1 {
			t.name = m.short(a.on[0].path)
		}
		for _, r := range a.on {
			t.rows = append(t.rows, r.id)
		}
		t.work = func(ctx context.Context, p *engine.Progress) (int64, string, error) {
			n := 0
			freed, err := env.RemoveSuggestions(ctx, t.rows, func(string) { p.Set(n, len(t.rows)); n++ })
			return freed, "Freed " + engine.Bytes(freed), err
		}
		return []*task{t}
	}
	var out []*task
	for _, r := range a.on {
		if m.busyRow(r.id) {
			continue
		}
		out = append(out, m.rowTask(env, r, a.id))
	}
	return out
}

func (m *model) rowTask(env engine.Env, r row, id string) *task {
	return &task{rows: []string{r.id}, verb: doing[id], action: id, name: m.short(r.path),
		work: func(ctx context.Context, _ *engine.Progress) (int64, string, error) { return act(ctx, env, r, id) }}
}

// freeSpace offers everything worth doing in one go.
func (m *model) freeSpace() {
	now, later := m.env.Plan(slices.DeleteFunc(slices.Clone(m.items), func(it engine.Item) bool { return m.busyRow(it.Path) }))
	if len(now)+len(later) == 0 {
		m.say("Nothing worth doing now: what can be small already is.")
		return
	}
	var saves int64
	for _, s := range now {
		saves += s.Saves
	}
	packs := slices.ContainsFunc(now, func(s engine.Step) bool { return s.Action == "archive" })
	askLater := len(later) > 0
	idle, background := false, false
	disk := m.env.Disk(m.env.Home)
	title := "Free about " + engine.Bytes(saves)
	if len(now) == 0 {
		title = "Free space by itself"
	}
	d := &dialog{title: title}
	d.body = func() []line {
		var out []line
		for i, s := range now {
			if i == 6 {
				out = append(out, line{text: fmt.Sprintf("and %d more", len(now)-i), dim: true})
				break
			}
			what := map[string]string{"compress": "keep compressed", "archive": "archive"}[s.Action]
			out = append(out, line{text: fmt.Sprintf("%9s  %-15s  %s", engine.Bytes(s.Saves), what, m.short(s.Path))})
		}
		if len(now) > 0 {
			out = append(out, line{})
		} else {
			out = append(out, line{text: "Everything here was used lately, so nothing is packed away now."}, line{})
		}
		if packs {
			out = append(out, line{text: "Archived folders were not used for a while. Each is packed, read back and compared before the folder goes. Restore one with a keypress, or let cachezip run do it."})
		}
		out = append(out, line{text: "Nothing is deleted for good, and folders in use are left alone.", dim: true})
		if disk.Install != "" {
			out = append(out, line{text: "To also shrink folders you use every day: " + disk.Install, dim: true})
		}
		return out
	}
	yes := "Yes, free " + engine.Bytes(saves)
	if len(now) == 0 {
		yes = "Yes, do that"
	}
	d.options = func() []option {
		var out []option
		if askLater {
			out = append(out, option{label: check(idle) + fmt.Sprintf("Archive %s later, once idle", plural(len(later), "more folder")),
				note: fmt.Sprintf("after %d quiet days, by a background job", m.conf.IdleDays), pick: func() { idle = !idle; background = idle }})
		}
		blocked := ""
		if len(now) == 0 && !idle {
			blocked = "tick the line above first"
		}
		return append(out, option{label: "No, go back", pick: m.close, safe: true}, option{label: yes, blocked: blocked, pick: d.yes})
	}
	d.yes = func() {
		if len(now) == 0 && !idle {
			return
		}
		m.dialog = nil
		if background && !m.env.ScheduleInstalled() {
			if err := m.env.Set("background", "", "on"); err != nil {
				m.fail(fmt.Errorf("could not add the background job, so nothing was changed: %w", err))
				return
			}
		}
		var all []*task
		add := func(steps []engine.Step) {
			for _, s := range steps {
				it := s.Item
				all = append(all, m.rowTask(m.env, row{id: it.Path, path: it.Path, size: it.Size, item: &it}, s.Action))
			}
		}
		add(now)
		if idle {
			add(later)
		}
		m.enqueue(all...)
	}
	m.show(d)
}
