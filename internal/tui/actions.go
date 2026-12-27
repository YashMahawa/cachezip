package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/YashMahawa/cachezip/internal/engine"
)

// action is something that can be done to the targets.
type action struct {
	id, label, note string
	on              []row  // the targets it applies to
	blocked         string // why it applies to none
	suggested       bool
}

// refuse says why an action does not fit a row, or "".
func (m *model) refuse(r row, id string) string {
	if m.busyRow(r.id) {
		return "already in the queue"
	}
	if t := m.taskOf(r.id); t != nil && t.state == done && m.working != "" {
		return "just done; the list is updated when the queue is through"
	}
	if s := r.sugg; s != nil {
		if !slices.Contains(s.Actions, id) {
			return "not possible for this one"
		}
		if id == "restore" && r.plan != nil {
			return r.plan.Why
		}
		return ""
	}
	it := r.item
	switch {
	case id == "restore":
		if r.plan == nil {
			return "already an ordinary folder"
		}
		return r.plan.Why
	case it.Archived:
		return "archived: decompress it first"
	case it.Live != nil && (id == "archive" || id == "idle"):
		return "decompress it first"
	case id == "compress" && it.Live != nil:
		if it.Live.New < 4096 {
			return "nothing new to compress"
		}
	case id == "compress":
		return m.method(it.Path).blocked
	case id == "clean" && it.Proof == "":
		return "not proven rebuildable"
	case id == "idle" && it.Proof == "":
		return "never automatic for folders not proven rebuildable"
	}
	return ""
}

func (m *model) actions() []action {
	on := m.targets()
	if len(on) == 0 {
		return nil
	}
	one := on[0]
	if t := m.taskOf(one.id); len(on) == 1 && t != nil && t.state == done && m.working != "" {
		return nil // the list still shows how it was before
	}
	if t := m.taskOf(one.id); len(on) == 1 && t != nil && t.active() {
		if t.state == waiting {
			return []action{{id: "drop", label: "Take out of the queue", note: "nothing has been changed yet", on: on}}
		}
		return []action{{id: "drop", label: "Stop", note: "what is half done is put back", on: on}}
	}
	var list []action
	images := slices.ContainsFunc(on, func(r row) bool { return r.sugg != nil })
	if images && m.tab == tabCompressed { // possibly beside folders
		list = []action{{id: "restore", label: "Decompress", note: "load Docker images back, unpack folders"}}
	} else if images {
		list = []action{
			{id: "compress", label: "Pack away", note: "kept as a smaller archive outside Docker"},
			{id: "restore", label: "Decompress", note: "load it back into Docker"},
			{id: "delete", label: "Delete", note: "gone for good"},
		}
	} else {
		compress := action{id: "compress", label: "Keep compressed", note: "still usable; new files get smaller too"}
		restore := action{id: "restore", label: "Decompress", note: "back to a normal folder; every file is checked"}
		if len(on) == 1 && one.item.Live != nil {
			compress.label, compress.note = "Compress new files", engine.Bytes(one.item.Live.New)+" written since the last time"
		}
		if p := one.plan; len(on) == 1 && p != nil && p.Fits {
			restore.note = fmt.Sprintf("%s → %s, leaves %s free", engine.Bytes(p.Now), engine.Bytes(p.Unpacked), engine.Bytes(p.FreeAfter))
		}
		list = []action{compress, restore,
			{id: "archive", label: "Archive now", note: "smallest; restore it before building"},
			{id: "idle", label: "Archive when idle", note: fmt.Sprintf("by itself, after %d quiet days", m.conf.IdleDays)},
			{id: "leave", label: "Leave alone", note: "never touch it"},
			{id: "clean", label: "Delete", note: "the next build recreates it"},
		}
	}
	best := ""
	if len(on) == 1 && one.item != nil {
		best = m.env.Suggested(*one.item)
	}
	if m.tab == tabCompressed { // decompressing is what this page is for
		if i := slices.IndexFunc(list, func(a action) bool { return a.id == "restore" }); i > 0 {
			r := list[i]
			list = slices.Insert(slices.Delete(list, i, i+1), 0, r)
		}
		best = "" // first in the list, but not advice to undo the saving
	}
	out := list[:0]
	for _, a := range list {
		for _, r := range on {
			if why := m.refuse(r, a.id); why == "" {
				a.on = append(a.on, r)
			} else if a.blocked == "" {
				a.blocked = why
			}
		}
		if len(a.on) > 0 {
			a.blocked = ""
		}
		// What can never apply here is left out; what is merely blocked says why.
		if a.blocked != "" && !(a.id == "restore" && one.plan != nil) && (a.id == "restore" || one.sugg != nil || one.item.Archived) {
			continue
		}
		if len(on) > 1 && a.blocked == "" && len(a.on) < len(on) {
			a.note = fmt.Sprintf("%d of the %d", len(a.on), len(on))
		}
		a.suggested = a.id == best && a.blocked == ""
		out = append(out, a)
	}
	return out
}

func (m *model) actionCursor(list []action) int {
	if m.act >= 0 && m.act < len(list) {
		return m.act
	}
	if i := slices.IndexFunc(list, func(a action) bool { return a.suggested }); i >= 0 {
		return i
	}
	return max(0, slices.IndexFunc(list, func(a action) bool { return a.blocked == "" }))
}

func (m *model) choose(a action) {
	switch {
	case a.id == "drop":
		m.drop(a.on[0].id)
		m.focus = false
	case a.blocked != "":
		m.message, m.failed = a.label+": "+a.blocked, true
	default:
		m.message = ""
		m.review(a)
	}
}

// review lists exactly what will happen, and asks the questions that would
// otherwise come up too late. "No" is where the cursor starts.
func (m *model) review(a action) {
	caches := !slices.ContainsFunc(a.on, func(r row) bool { return r.item == nil })
	var size, free int64
	for _, r := range a.on {
		size += r.size
		free += r.free
	}
	what := m.short(a.on[0].path)
	if len(a.on) > 1 {
		what = fmt.Sprintf("%d items", len(a.on))
	}

	inPlace, canSwitch := false, false
	background, askBackground := false, false
	if caches {
		switch a.id {
		case "restore":
			inPlace = m.conf.InPlaceRestore
			canSwitch = slices.ContainsFunc(a.on, func(r row) bool { return r.item.Archived })
		case "archive":
			inPlace = m.conf.InPlaceArchive
			canSwitch = !slices.ContainsFunc(a.on, func(r row) bool { return !m.offered(r.path) })
		case "compress", "idle":
			askBackground = !m.env.ScheduleInstalled()
			background = askBackground
		}
	}

	// Looked up beside the dialog, so it opens at once.
	var inUse *struct {
		done bool
		why  string
	}
	if caches && a.id != "idle" && a.id != "leave" {
		inUse = &struct {
			done bool
			why  string
		}{}
		on := slices.Clone(a.on)
		m.async(func() func() {
			why := ""
			for _, r := range on {
				if w := engine.BusyFor(r.item.Cache, r.item.Archived); w != "" {
					if why = w; len(on) > 1 {
						why = m.short(r.path) + ": " + w
					}
					break
				}
			}
			return func() { inUse.done, inUse.why = true, why }
		})
	}
	d := &dialog{title: a.label + ": " + what}
	d.body = func() []line {
		var out []line
		if len(a.on) > 1 {
			for i, r := range a.on {
				if i == 6 {
					out = append(out, line{text: fmt.Sprintf("and %d more", len(a.on)-i), dim: true})
					break
				}
				out = append(out, line{text: fmt.Sprintf("%9s  %s", engine.Bytes(r.size), m.short(r.path))})
			}
			out = append(out, line{})
		} else {
			out = append(out, line{text: m.name(a.on[0].path), dim: true}, line{})
		}
		switch {
		case !caches && a.id == "delete":
			out = append(out, line{text: "Frees " + engine.Bytes(size) + ". This cannot be undone.", warn: true})
		case !caches && a.id == "compress":
			out = append(out, line{text: "Saved to a checked archive, then removed from Docker. Stopped if it would not save much."})
		case a.id == "restore" && a.on[0].plan != nil:
			env := m.env
			env.InPlaceRestore = &inPlace
			var plans []engine.Unpack
			var grows int64
			for _, r := range a.on {
				p := *r.plan
				if r.item != nil {
					p, _ = env.Unpacking(*r.item)
				}
				plans = append(plans, p)
				grows += p.Unpacked - p.Now
			}
			fit, after := engine.FitAll(plans)
			out = append(out, line{text: fmt.Sprintf("Takes about %s more. %s free now, %s after.", engine.Bytes(grows), engine.Bytes(plans[0].Free), engine.Bytes(max(0, plans[0].Free-grows)))})
			switch {
			case fit < len(plans) && len(plans) > 1:
				out = append(out, line{text: fmt.Sprintf("Only %d of the %d fit. The others stay compressed and safe.", fit, len(plans)), warn: true})
			case fit < len(plans):
				out = append(out, line{text: "Not enough room this way: " + plans[0].Why + ".", warn: true})
			case after < 5<<30:
				out = append(out, line{text: "That leaves little free space.", warn: true})
			}
			if caches {
				out = append(out, line{text: "Every file is checked, then the compressed copy is deleted."})
			} else {
				out = append(out, line{text: "Docker images are loaded back; folders are checked file by file. Then the compressed copies are deleted."})
			}
		case !caches:
			out = append(out, line{text: "Loaded back into Docker, then the archive is deleted."})
		case a.id == "compress":
			out = append(out, line{text: "Frees about " + engine.Bytes(free) + " of " + engine.Bytes(size) + "."})
		case a.id == "archive":
			out = append(out, line{text: engine.Bytes(size) + " is packed and checked, then the folder is removed."})
		case a.id == "restore":
			out = append(out, line{text: "Every file is checked, then the compressed copy is deleted."})
		case a.id == "clean":
			out = append(out, line{text: "Frees " + engine.Bytes(size) + "."})
		case a.id == "idle":
			out = append(out, line{text: fmt.Sprintf("Nothing changes now. After %d quiet days it is packed away.", m.conf.IdleDays)})
		case a.id == "leave":
			out = append(out, line{text: "cachezip will not touch it."})
		}
		if inUse != nil {
			switch {
			case !inUse.done:
				out = append(out, line{text: "Checking that no build is using it", dim: true})
			case inUse.why != "":
				out = append(out, line{text: "In use now: " + inUse.why + ". It would be left alone until that ends.", warn: true})
			default:
				out = append(out, line{text: "No build is using it. This is checked again before anything changes.", dim: true})
			}
		}
		if caches {
			env := m.env
			seen := map[string]bool{}
			for _, r := range a.on {
				for _, s := range env.Advice(*r.item, a.id) {
					// Already answered by the choice below.
					if !seen[s] && !(askBackground && strings.Contains(s, "background job")) {
						seen[s] = true
						out = append(out, line{text: s, warn: a.id == "clean" || strings.HasPrefix(s, "It is not")})
					}
				}
			}
		} else {
			for _, r := range a.on {
				if r.sugg != nil && r.sugg.Keeps != "" && len(a.on) == 1 {
					out = append(out, line{text: "Stays: " + m.name(r.sugg.Keeps)})
				}
			}
		}
		return out
	}
	yes := strings.ToLower(a.label)
	if len(a.on) > 1 {
		yes += fmt.Sprintf(" (%d)", len(a.on))
	}
	d.options = func() []option {
		var out []option
		if askBackground {
			note := "off: you run cachezip yourself, and after every restart"
			if a.id == "idle" {
				note = "off: nothing will ever be archived by itself"
			}
			if background {
				note = fmt.Sprintf("on: adds a job to your account that runs every %d minutes", m.conf.EveryMinutes)
			}
			out = append(out, option{label: check(background) + "Let the background job look after it", note: note, pick: func() { background = !background }})
		}
		if canSwitch {
			note := "off: needs room for both copies at once"
			if inPlace {
				note = "on: each part is deleted once its copy is checked"
			}
			out = append(out, option{label: check(inPlace) + "Free space as it goes", note: note, pick: func() { inPlace = !inPlace }})
		}
		return append(out, option{label: "No, go back", pick: m.close, safe: true}, option{label: "Yes, " + yes, pick: d.yes})
	}
	d.yes = func() {
		m.dialog = nil
		if askBackground && background {
			if err := m.env.Set("background", "", "on"); err != nil {
				m.fail(fmt.Errorf("could not add the background job, so nothing was changed: %w", err))
				return
			}
		}
		env := m.env
		if canSwitch {
			env.InPlaceArchive, env.InPlaceRestore = &inPlace, &inPlace
		}
		all := m.tasks(env, a)
		clear(m.ticked)
		m.focus, m.act = false, -1
		m.enqueue(all...)
	}
	m.show(d)
}

func check(on bool) string {
	if on {
		return "[x] "
	}
	return "[ ] "
}

var doing = map[string]string{"compress": "Compressing", "archive": "Archiving", "restore": "Decompressing", "clean": "Deleting", "delete": "Deleting", "idle": "Saving", "leave": "Saving"}

func act(ctx context.Context, env engine.Env, r row, id string) (freed int64, text string, err error) {
	if r.sugg != nil {
		if id == "restore" {
			return 0, "Loaded back into Docker", env.RestoreImage(ctx, r.id)
		}
		text, err := env.CompressImage(ctx, r.id)
		return 0, text, err
	}
	it := *r.item
	switch id {
	case "compress":
		if err := env.SetMode(it.Path, engine.ModeCompress); err != nil {
			return 0, "", err
		}
		res, err := env.Compress(ctx, it.Cache, nil)
		freed := res.Before - res.After
		text := "Freed " + engine.Bytes(freed)
		if res.Files == 0 && err == nil {
			text = "Nothing new to compress"
		}
		if res.Failed+res.Skipped > 0 {
			text += fmt.Sprintf("; %d files were skipped", res.Failed+res.Skipped)
		}
		return freed, text, err
	case "archive":
		a, err := env.Archive(ctx, it.Cache, true) // the review said so if it is unproven
		return it.Size - a.Packed, fmt.Sprintf("Packed %s into %s", engine.Bytes(a.Bytes), engine.Bytes(a.Packed)), err
	case "restore":
		return 0, "Decompressed to " + engine.Bytes(max(it.Logical, it.Size)), env.RestoreAndMark(ctx, it.Path)
	case "clean":
		return it.Size, "Freed " + engine.Bytes(it.Size), env.Clean(it.Cache)
	case "idle":
		return 0, "Will be archived once idle", env.SetMode(it.Path, engine.ModeArchive)
	}
	return 0, "Left alone from now on", env.SetMode(it.Path, engine.ModeLeave)
}

func (m *model) applyModes() {
	if m.working != "" {
		return
	}
	m.confirm("Apply your choices now?", []string{"Compresses new files in folders you keep compressed, and packs those set to archive when idle.", "Folders without a choice are not touched."}, "Yes, run now", func() {
		env := m.env
		m.enqueue(&task{verb: "Applying your choices", action: "auto", work: func(ctx context.Context, _ *engine.Progress) (int64, string, error) {
			done, err := env.Auto(ctx)
			n := 0
			for _, a := range done {
				if a.Action == "skip" {
					err = errors.Join(err, fmt.Errorf("%s: %s", a.Path, a.Detail))
				} else {
					n++
				}
			}
			return 0, fmt.Sprintf("%d folders changed", n), err
		}})
	})
}

// ---- dialogs

type line struct {
	text      string
	dim, warn bool
}

type option struct {
	label, note, blocked string
	tag                  string // a word beside the label
	safe                 bool   // where the cursor starts
	pick                 func()
}

type dialog struct {
	title   string
	body    func() []line
	options func() []option
	cur     int
	yes     func()
	typed   *string
	onText  func(string)
}

func (m *model) show(d *dialog) {
	if d.options != nil {
		d.cur = max(0, slices.IndexFunc(d.options(), func(o option) bool { return o.safe }))
	}
	m.dialog = append(m.dialog, d)
}

func (m *model) close() { m.dialog = m.dialog[:max(0, len(m.dialog)-1)] }

func (m *model) confirm(title string, text []string, yes string, do func()) {
	d := &dialog{title: title}
	d.body = func() []line {
		var out []line
		for _, t := range text {
			out = append(out, line{text: t})
		}
		return out
	}
	d.yes = func() { m.close(); do() }
	d.options = func() []option {
		return []option{{label: "No, go back", safe: true, pick: m.close}, {label: yes, pick: d.yes}}
	}
	m.show(d)
}

func (m *model) dialogKey(k string) {
	d := m.dialog[len(m.dialog)-1]
	if d.typed != nil {
		switch k {
		case "enter":
			text := strings.TrimSpace(*d.typed)
			m.close()
			if text != "" {
				d.onText(text)
			}
		case "esc":
			m.close()
		case "backspace":
			if r := []rune(*d.typed); len(r) > 0 {
				*d.typed = string(r[:len(r)-1])
			}
		default:
			if len([]rune(k)) == 1 {
				*d.typed += k
			}
		}
		return
	}
	var list []option
	if d.options != nil {
		list = d.options()
	}
	switch k {
	case "esc", "q", "n", "left", "backspace":
		m.close()
	case "y":
		if d.yes != nil {
			d.yes()
		}
	default:
		pickKey(k, list, &d.cur)
	}
}

// pickKey moves through and takes options, everywhere options appear.
func pickKey(k string, list []option, cur *int) {
	if len(list) == 0 {
		return
	}
	*cur = min(*cur, len(list)-1)
	switch k {
	case "up", "k", "shift+tab":
		*cur = (*cur + len(list) - 1) % len(list)
	case "down", "j", "tab":
		*cur = (*cur + 1) % len(list)
	case "enter", " ", "right":
		if o := list[*cur]; o.blocked == "" && o.pick != nil {
			o.pick()
		}
	}
}

func (m *model) help() {
	keys := [][2]string{
		{"↑ ↓", "move; hold Shift to select on the way"}, {"Space", "select and go down; a selects all"}, {"Enter", "choose what to do with them"},
		{"f", "free space: everything worth doing, in one go"},
		{"Tab", "next page (or 1 to 4)"}, {"/", "filter"}, {"s", "change the order"}, {"u", "apply your choices now"},
		{"r", "look again"}, {"Esc", "back, clear the selection, or stop safely"}, {"q", "quit"}, {"", ""},
		{"Mouse", "click a row, then an action"}, {"", "drag over rows to select several"}, {"", "right-click selects, column heads sort"},
	}
	m.show(&dialog{title: "Help",
		body: func() []line {
			var out []line
			for _, k := range keys {
				out = append(out, line{text: fmt.Sprintf("%-7s %s", k[0], k[1])})
			}
			return append(out, line{}, line{text: "You can go on while something runs: more work is queued. Folders in use are never touched.", dim: true})
		},
		options: func() []option { return []option{{label: "Close", pick: m.close}} }})
}

// ---- settings

func (m *model) settingRows() []engine.Setting {
	return append(slices.Clone(m.settings),
		engine.Setting{Key: "~apply", Group: "More", Label: "Apply choices now", Help: "what the background job does, once", Choices: []string{"run"}},
		engine.Setting{Key: "~intro", Group: "More", Label: "Introduction", Help: "go through the main questions again", Choices: []string{"start"}})
}

func (m *model) settingKey(k string) {
	all := m.settingRows()
	s := all[min(m.cur[tabSettings], len(all)-1)]
	if s.List {
		if k != "left" && k != "h" {
			m.editList(s.Key)
		}
		return
	}
	i := slices.Index(s.Choices, s.Value)
	step := 1
	if k == "left" || k == "h" {
		step = -1
		i = max(i, 0)
	}
	m.set(s, s.Choices[(i+step+len(s.Choices))%len(s.Choices)])
}

func (m *model) set(s engine.Setting, value string) {
	switch s.Key {
	case "~apply":
		m.applyModes()
		return
	case "~intro":
		m.startIntro()
		return
	}
	apply := func() {
		m.message = ""
		if err := m.env.Set(s.Key, "", value); err != nil {
			m.fail(err)
		}
		m.reload()
		m.resort()
	}
	if s.Key == "background" && value == "on" && s.Value != "on" {
		m.confirm("Run in the background?", []string{fmt.Sprintf("Adds a job to your account that runs every %d minutes at low priority.", m.conf.EveryMinutes), "It only acts on folders you made a choice for, and mounts compressed ones after a restart."}, "Yes, add it", apply)
		return
	}
	apply()
}

// editAgents installs or removes the skill, one agent at a time or all found.
func (m *model) editAgents() {
	d := &dialog{title: "Teach your AI agents"}
	teach := func(key string, on bool) {
		m.message = ""
		if err := m.env.Teach(key, on); err != nil {
			m.fail(err)
		} else if on {
			m.say("Installed. Start the agent again and ask it to free some disk space.")
		} else {
			m.say("Removed.")
		}
		m.reload()
	}
	agents := m.env.Agents()
	d.body = func() []line {
		return []line{{text: "Installs a short skill file that teaches them cachezip. They still ask before moving or deleting anything.", dim: true}}
	}
	d.options = func() []option {
		var out []option
		missing := false
		for _, a := range agents {
			o := option{label: check(a.Installed) + a.Name, pick: func() { teach(a.Key, !a.Installed); agents = m.env.Agents() }}
			if !a.Found && !a.Installed {
				o.tag = "not found here"
			}
			if a.Edited {
				o.blocked = "changed by hand, so it stays as it is"
			}
			missing = missing || a.Found && !a.Installed
			out = append(out, o)
		}
		if missing {
			out = append([]option{{label: "All agents found here", pick: func() { teach("all", true); agents = m.env.Agents() }}}, out...)
		}
		return append(out, option{label: "Done", safe: true, pick: m.close})
	}
	m.show(d)
}

func (m *model) editList(key string) {
	if key == "agents" {
		m.editAgents()
		return
	}
	find := func() engine.Setting {
		return m.settings[slices.IndexFunc(m.settings, func(s engine.Setting) bool { return s.Key == key })]
	}
	change := func(op, value string) {
		if err := m.env.Set(key, op, value); err != nil {
			m.fail(err)
			return
		}
		m.message = ""
		m.reload()
		if key != "extra" || op == "add" {
			m.scan()
		}
	}
	d := &dialog{title: find().Label}
	d.body = func() []line { return []line{{text: find().Help, dim: true}} }
	d.options = func() []option {
		out := []option{{label: "+ Add a folder", pick: func() {
			typed := "~/"
			m.show(&dialog{title: "Add a folder", typed: &typed, onText: func(v string) { change("add", v) },
				body: func() []line {
					return []line{{text: "> " + typed + "▏"}, {}, {text: "Enter adds it, Esc goes back.", dim: true}}
				}})
		}}}
		for _, v := range find().Values {
			out = append(out, option{label: m.name(v), tag: "remove", pick: func() { change("remove", v) }})
		}
		return append(out, option{label: "Done", safe: true, pick: m.close})
	}
	m.show(d)
}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}
