package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// FreeSpace is what is left on the disk holding path.
func FreeSpace(path string) int64 {
	n, _ := freeSpace(existingParent(path))
	return n
}

// Suggested is the action that fits a cache best: "compress", "archive",
// "idle", "restore", "leave" or "" for none. It is advice; nothing acts on it.
func (e Env) Suggested(it Item) string {
	c, err := e.Load()
	if err != nil {
		return ""
	}
	method, _ := CanCompress(it.Path)
	native := method != "" && !UsesMount(it.Path)
	switch {
	case it.Archived:
		return "restore"
	case it.Live != nil:
		if it.Live.New >= packWorth {
			return "compress"
		}
		return ""
	case it.Mode != "" && it.Mode != ModeLeave:
		return ""
	case it.Saving < 1<<20:
		return "leave"
	case method != "" && (native || c.Prefer == "compress") && c.Prefer != "archive":
		return "compress"
	case it.Proof == "":
		return "leave"
	case it.Usage == "old":
		return "archive"
	}
	return "idle"
}

// Advice says what someone should know before taking an action, so nothing
// about it is a surprise later. Interfaces show it with the confirmation.
func (e Env) Advice(it Item, action string) []string {
	background := e.ScheduleInstalled()
	var out []string
	switch action {
	case "compress":
		if UsesMount(it.Path) || it.Live != nil {
			out = append(out, "Tools use it as usual, through a mount. Reads and builds are a little slower.")
			if !background {
				out = append(out, "After a restart it has to be mounted again. The background job does that; otherwise run cachezip mount.")
			}
		} else {
			out = append(out, "Tools use it as usual.")
			if !background {
				out = append(out, "New files stay uncompressed until the next run. The background job does that for you.")
			}
		}
	case "archive":
		out = append(out, "The folder is gone until you restore it. A build before that starts from nothing, unless you use cachezip run or the shell hook.")
	case "idle":
		if !background {
			out = append(out, "Only the background job archives idle folders, and it is off.")
		}
		out = append(out, "Once archived, restore it before building, or build with cachezip run.")
	case "clean":
		out = append(out, "This cannot be undone. The next build recreates it, which can take long and need the network.")
	}
	if it.Proof == "" && action == "archive" {
		out = append(out, "It is not proven rebuildable. Keep a copy if unsure.")
	}
	return out
}

// RemoveSuggestions deletes several items from one fresh look at the disk.
func (e Env) RemoveSuggestions(ctx context.Context, ids []string, progress func(string)) (freed int64, err error) {
	all, err := e.Suggest(ctx)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, id := range ids {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		i := slices.IndexFunc(all, func(s Suggestion) bool { return s.ID == id })
		if i < 0 {
			errs = append(errs, errors.New("one item is no longer suggested; look again"))
			continue
		}
		if progress != nil {
			progress(all[i].Path)
		}
		if err := e.removeFound(ctx, all[i]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", all[i].Path, err))
			continue
		}
		freed += all[i].Size
	}
	return freed, errors.Join(errs...)
}

// Summary shortens joined errors to one line.
func Summary(err error) string {
	lines := strings.Split(err.Error(), "\n")
	if len(lines) == 1 {
		return lines[0]
	}
	return fmt.Sprintf("%s (and %d more)", lines[0], len(lines)-1)
}
