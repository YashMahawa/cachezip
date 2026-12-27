package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Setting is one preference. The CLI, TUI and MCP server all use this table, so
// each of them can see and change everything.
type Setting struct {
	Key     string   `json:"key"`
	Group   string   `json:"group"`
	Label   string   `json:"label"`
	Help    string   `json:"help"`
	Choices []string `json:"choices,omitempty"`
	List    bool     `json:"list,omitempty"` // a add or remove; folders, except for agents
	Value   string   `json:"value"`
	Values  []string `json:"values,omitempty"`
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

var numbers = map[string]struct{ min, max int }{"idle-days": {1, 3650}, "settle-minutes": {0, 1440}, "run-every": {5, 1440}, "reuse-minutes": {0, 1440}}

// Settings returns every preference with its current value.
func (e Env) Settings() ([]Setting, error) {
	c, err := e.Load()
	if err != nil {
		return nil, err
	}
	sw := []string{"on", "off"}
	return []Setting{
		{Key: "folders", Group: "Where", Label: "Folders to scan", Help: "projects are looked for in these", List: true, Values: c.Roots},
		{Key: "extra", Group: "Where", Label: "Extra caches", Help: "other folders to treat as caches", List: true, Values: c.Extra},
		{Key: "ignore", Group: "Where", Label: "Never look in", Help: "skipped completely", List: true, Values: c.Ignore},
		{Key: "reuse-minutes", Group: "Where", Label: "Trust sizes for (min)", Help: "changed folders are measured at once anyway; 0 always measures all", Choices: []string{"0", "10", "60"}, Value: strconv.Itoa(c.ReuseMinutes)},
		{Key: "prefer", Group: "Saving space", Label: "Suggest first", Help: "auto looks at how you use each folder and at the disk", Choices: []string{"auto", "compress", "archive"}, Value: c.Prefer},
		{Key: "idle-days", Group: "Saving space", Label: "Idle after (days)", Help: "quiet this long before archiving", Choices: []string{"7", "14", "30", "60", "90"}, Value: strconv.Itoa(c.IdleDays)},
		{Key: "strength", Group: "Saving space", Label: "Compression", Help: "small saves more and takes longer", Choices: []string{"fast", "balanced", "small"}, Value: c.Strength},
		{Key: "in-place-archive", Group: "Saving space", Label: "Free space while archiving", Help: "deletes each part once its copy is checked, where the disk can", Choices: sw, Value: onOff(c.InPlaceArchive)},
		{Key: "in-place-restore", Group: "Saving space", Label: "Free space while restoring", Help: "shrinks the archive as files come back", Choices: sw, Value: onOff(c.InPlaceRestore)},
		{Key: "background", Group: "Background", Label: "Run in the background", Help: "applies your choices; mounts compressed caches at login", Choices: []string{"off", "on"}, Value: onOff(e.ScheduleInstalled())},
		{Key: "run-every", Group: "Background", Label: "Run every (minutes)", Help: "how often the job runs", Choices: []string{"15", "30", "60", "240"}, Value: strconv.Itoa(c.EveryMinutes)},
		{Key: "settle-minutes", Group: "Background", Label: "Skip files newer than (min)", Help: "compression skips files written this recently", Choices: []string{"0", "10", "60"}, Value: strconv.Itoa(c.SettleMinutes)},
		{Key: "agents", Group: "AI agents", Label: "Taught to use CacheZip", Help: "installs a skill, so they can look after your disk; add or remove an agent, or all", List: true, Values: e.taught()},
		{Key: "accent", Group: "Look", Label: "Accent colour", Help: "uses your terminal's own palette", Choices: []string{"cyan", "green", "magenta", "yellow", "blue", "none"}, Value: c.Accent},
		{Key: "sort", Group: "Look", Label: "Sort by", Help: "order of the list", Choices: []string{"size", "saving", "oldest"}, Value: c.Sort},
		{Key: "layout", Group: "Look", Label: "Layout", Help: "compact shows more rows and hides the details", Choices: []string{"full", "compact"}, Value: c.Layout},
		{Key: "animations", Group: "Look", Label: "Animations", Help: "movement in the introduction and while working", Choices: sw, Value: onOff(c.Animations)},
	}, nil
}

// Set changes one preference. For lists, op is "add" or "remove".
func (e Env) Set(key, op, value string) error {
	all, err := e.Settings()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(all, func(s Setting) bool { return s.Key == key })
	if i < 0 {
		return fmt.Errorf("unknown setting %q", key)
	}
	s := all[i]
	c, err := e.Load()
	if err != nil {
		return err
	}
	if s.List {
		if key == "agents" && (op == "add" || op == "remove") {
			return e.Teach(value, op == "add")
		}
		if value == "" || (op != "add" && op != "remove") {
			return errors.New("give add or remove, then a folder")
		}
		if value == "~" || strings.HasPrefix(value, "~/") {
			value = filepath.Join(e.Home, value[1:])
		}
		abs, err := filepath.Abs(value)
		if err != nil {
			return err
		}
		list := map[string]*[]string{"folders": &c.Roots, "extra": &c.Extra, "ignore": &c.Ignore}[key]
		*list = slices.DeleteFunc(*list, func(p string) bool { return p == abs })
		if op == "add" {
			if info, err := os.Stat(abs); err != nil || !info.IsDir() {
				return fmt.Errorf("%s is not a folder", abs)
			}
			*list = append(*list, abs)
		}
		return e.Save(c)
	}
	n := 0
	if limits, ok := numbers[key]; ok {
		if n, err = strconv.Atoi(value); err != nil || n < limits.min || n > limits.max {
			return fmt.Errorf("%s takes a number from %d to %d", key, limits.min, limits.max)
		}
	} else if !slices.Contains(s.Choices, value) {
		return fmt.Errorf("%s takes one of: %s", key, strings.Join(s.Choices, ", "))
	}
	on := value == "on"
	switch key {
	case "idle-days":
		c.IdleDays = n
	case "settle-minutes":
		c.SettleMinutes = n
	case "reuse-minutes":
		c.ReuseMinutes = n
	case "run-every":
		c.EveryMinutes = n
	case "prefer":
		c.Prefer = value
	case "strength":
		c.Strength = value
	case "in-place-archive":
		c.InPlaceArchive = on
	case "in-place-restore":
		c.InPlaceRestore = on
	case "accent":
		c.Accent = value
	case "sort":
		c.Sort = value
	case "layout":
		c.Layout = value
	case "animations":
		c.Animations = on
	case "background":
		return e.setBackground(on)
	}
	if err := e.Save(c); err != nil {
		return err
	}
	// A new interval only takes effect once the job is rewritten.
	if key == "run-every" && e.ScheduleInstalled() {
		return e.setBackground(true)
	}
	return nil
}

func (e Env) setBackground(on bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return SetSchedule(e, exe, on)
}

// FinishIntro records that the introduction has been seen.
func (e Env) FinishIntro() error {
	c, err := e.Load()
	if err != nil {
		return err
	}
	c.Onboarded = true
	return e.Save(c)
}

// SetRoots replaces the folders to scan.
func (e Env) SetRoots(roots []string) error {
	c, err := e.Load()
	if err != nil {
		return err
	}
	c.Roots = roots
	return e.Save(c)
}
