package engine

import (
	"context"
	"encoding/binary"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Measuring reads the size of every file, which is most of the work of a scan.
// A scan therefore keeps the last result of each cache whose upper folders look
// untouched. New folders and source edits are always looked for, and nothing
// that changes a cache relies on a kept result.
type measured struct {
	At      time.Time `json:"at"`
	Mark    uint64    `json:"mark,omitempty"`
	Item    Item      `json:"item"`
	Cleared bool      `json:"cleared,omitempty"` // changed by us at At
}

const (
	quietAfter = 3 * 24 * time.Hour
	quietReuse = 24 * time.Hour // for caches nobody has written to for that long
	markDirs   = 4000
)

func (e Env) measuredFile() string { return filepath.Join(e.StateDir, "measured.json") }

func (e Env) loadMeasured() map[string]measured {
	all := map[string]measured{}
	_ = readJSON(e.measuredFile(), &all)
	return all
}

// mark changes when an entry is added, removed or replaced in the top three
// levels of a cache, which is where build tools write on every build.
func mark(root string) uint64 {
	h := fnv.New64a()
	n := 0
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || n >= markDirs {
			return
		}
		n++
		h.Write([]byte(dir))
		h.Write(binary.LittleEndian.AppendUint64(nil, uint64(info.ModTime().UnixNano())))
		if depth == 0 {
			return
		}
		entries, _ := os.ReadDir(dir)
		for _, en := range entries {
			if en.IsDir() {
				walk(filepath.Join(dir, en.Name()), depth-1)
			}
		}
	}
	walk(root, 2)
	return h.Sum64()
}

// measureOr reuses old when it is recent and the cache looks unchanged.
func measureOr(ctx context.Context, c Cache, old measured, reuse time.Duration) (measured, error) {
	now := time.Now()
	m := mark(c.Path) // before measuring, so a write meanwhile is noticed next time
	if reuse > 0 && !old.Cleared && old.Mark == m && old.Item.Path == c.Path {
		if now.Sub(old.Item.LastActive) > quietAfter {
			reuse = max(reuse, quietReuse)
		}
		if age := now.Sub(old.At); age >= 0 && age < reuse {
			old.Item.Cache = c
			return old, nil
		}
	}
	it, err := Measure(ctx, c)
	it.MeasuredAt = now
	return measured{At: now, Mark: m, Item: it}, err
}

// saveMeasured keeps what a scan learned, except about caches changed meanwhile.
func (e Env) saveMeasured(got map[string]measured) {
	for path, was := range e.loadMeasured() {
		if _, ok := got[path]; !ok && was.Item.Archived && exists(path) {
			got[path] = was // summaries of archives are keyed by their record
		} else if m, ok := got[path]; ok && was.Cleared && was.At.After(m.At) {
			got[path] = was
		}
	}
	_ = writeJSON(e.measuredFile(), got)
}

// forget makes the next scan measure path, and anything around it, again.
func (e Env) forget(path string) {
	all := e.loadMeasured()
	now := measured{At: time.Now(), Cleared: true}
	path = filepath.Clean(path)
	all[path] = now
	for p := range all {
		if strings.HasPrefix(path, p+string(filepath.Separator)) {
			all[p] = now
		}
	}
	_ = writeJSON(e.measuredFile(), all)
}
