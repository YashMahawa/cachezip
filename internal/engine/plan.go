package engine

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"slices"
	"strings"
)

// Step is one thing worth doing to one cache.
type Step struct {
	Item   Item   `json:"-"`
	Path   string `json:"path"`
	Action string `json:"action"` // compress, archive or idle
	Size   int64  `json:"size_bytes"`
	Saves  int64  `json:"saves_bytes"`
}

// Plan picks what suits each cache and this disk: compression where the disk
// has it, an archive for what is no longer used, and "archive when idle" for
// the rest. It never deletes, and leaves folders the user decided about, or
// that are not proven rebuildable and would have to be archived.
func (e Env) Plan(items []Item) (now, later []Step) {
	for _, it := range items {
		if it.Mode == ModeLeave {
			continue
		}
		s := Step{Item: it, Path: it.Path, Action: e.Suggested(it), Size: it.Size, Saves: it.Saving}
		switch s.Action {
		case "compress", "archive":
			now = append(now, s)
		case "idle":
			later = append(later, s)
		}
	}
	bySaving := func(a, b Step) int { return int(max(-1, min(1, b.Saves-a.Saves))) }
	slices.SortStableFunc(now, bySaving)
	slices.SortStableFunc(later, bySaving)
	return now, later
}

// Disk says how the disk under a folder can save space.
type Disk struct {
	Path    string `json:"path"`
	Method  string `json:"method,omitempty"` // how folders are kept compressed
	Mount   bool   `json:"mount"`            // through a mount, not by the disk itself
	Missing string `json:"missing,omitempty"`
	Install string `json:"install,omitempty"` // a command that adds what is missing
	Advice  string `json:"advice"`
}

func (e Env) Disk(path string) Disk {
	d := Disk{Path: path}
	var err error
	d.Method, err = CanCompress(existingParent(path))
	d.Mount = UsesMount(existingParent(path))
	switch {
	case err != nil:
		d.Method, d.Missing, d.Install = "", err.Error(), installCommand()
		d.Advice = "Folders you no longer use can be archived. To also keep used folders compressed, install the missing packages."
		if d.Install == "" {
			d.Advice = "Folders you no longer use can be archived."
		}
	case d.Mount:
		d.Advice = "Unused folders are best archived. Used ones can be kept compressed through a mount, which makes reads a little slower."
	default:
		d.Advice = "This disk compresses files by itself. Folders stay usable, and tools notice nothing."
	}
	return d
}

// installCommand adds the mount tools with this system's package manager.
func installCommand() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	for _, pm := range [][3]string{
		{"pacman", "sudo pacman -S --needed ", livePackages},
		{"apt", "sudo apt install ", livePackages},
		{"dnf", "sudo dnf install ", livePackages},
		{"zypper", "sudo zypper install ", strings.Replace(livePackages, "squashfs-tools", "squashfs", 1)},
		{"apk", "sudo apk add ", livePackages},
	} {
		if _, err := exec.LookPath(pm[0]); err == nil {
			return pm[1] + pm[2]
		}
	}
	return ""
}

// IsLocked reports that another CacheZip, such as the background job, is at work.
func IsLocked(err error) bool { return errors.Is(err, errLocked) }

// Do carries out one step of a plan and returns the space it gave back.
func (e Env) Do(ctx context.Context, s Step) (int64, error) {
	switch s.Action {
	case "compress":
		if err := e.SetMode(s.Path, ModeCompress); err != nil {
			return 0, err
		}
		r, err := e.Compress(ctx, s.Item.Cache, nil)
		return r.Before - r.After, err
	case "archive":
		m, err := e.Archive(ctx, s.Item.Cache, false)
		if err != nil {
			return 0, err
		}
		return s.Size - m.Packed, nil
	case "idle":
		return 0, e.SetMode(s.Path, ModeArchive)
	}
	return 0, errors.New("unknown step " + s.Action)
}

// Version is set when a release is built.
var Version = "dev"
