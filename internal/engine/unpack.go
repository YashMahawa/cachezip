package engine

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Unpack forecasts what decompressing one thing takes.
type Unpack struct {
	Path      string `json:"path"`
	ID        string `json:"id,omitempty"` // Docker images: for restore-image
	How       string `json:"how"`          // archive, mount, disk or docker
	Now       int64  `json:"size_now_bytes"`
	Unpacked  int64  `json:"size_unpacked_bytes"`
	Needs     int64  `json:"needs_free_bytes"` // while it runs, with a margin
	Free      int64  `json:"free_now_bytes"`
	FreeAfter int64  `json:"free_after_bytes"`
	Fits      bool   `json:"fits"`
	Tight     bool   `json:"tight"` // fits, but leaves little
	Why       string `json:"why_not,omitempty"`
}

const tightSpace = 5 << 30

// worthListing ignores the odd file a system tool compressed. Replaceable in tests.
var worthListing int64 = 1 << 20

// expander is a backend that can also turn files back.
type expander interface {
	Expand(ctx context.Context, files []string) (failed int, err error)
}

var errNoExpand = errors.New("turning files back is not supported on this disk yet; they work as normal files")

// restoreNeed is the free space restoring an archive takes at its peak.
func restoreNeed(bytes, packed, largest int64, entries int, inPlace bool) int64 {
	need := bytes
	if inPlace {
		need = min(bytes, bytes-packed+segmentBytes+largest)
	}
	return max(need, 0) + int64(entries)*4096 + margin
}

// Unpacking forecasts decompressing it. False means it is not compressed.
func (e Env) Unpacking(it Item) (Unpack, bool) {
	u := Unpack{Path: it.Path, Now: it.Size, How: "archive"}
	shared := true // both copies are on one disk
	switch {
	case it.Archived:
		u.Unpacked = max(it.Unpacked, it.Logical)
		u.Needs = restoreNeed(it.Logical, it.Size, it.Largest, it.Files, e.InPlaceRestoreFor(it.Path))
		shared = sameDisk(e.StateDir, it.Path)
	case it.Live != nil:
		u.How, u.Unpacked = "mount", it.Logical+int64(it.Files)*4096
		u.Needs = it.Logical + int64(it.Files)*8192 + margin
		shared = sameDisk(e.StateDir, filepath.Dir(it.Path))
	case it.DiskSaves >= worthListing || it.Mode == ModeCompress:
		u.How, u.Unpacked, u.Needs = "disk", it.Size+it.DiskSaves, it.DiskSaves+it.Largest+margin
		if b, err := backendFor(it.Path); err != nil {
			u.Why = err.Error()
		} else if _, ok := b.(mountBackend); ok {
			return u, false // chosen, but not compressed yet
		} else if _, ok := b.(expander); !ok {
			u.Why = errNoExpand.Error()
		}
	default:
		return u, false
	}
	u.judge(FreeSpace(filepath.Dir(it.Path)), shared)
	return u, true
}

func (u *Unpack) judge(free int64, shared bool) {
	u.Free, u.FreeAfter = free, free-u.Unpacked
	if shared {
		u.FreeAfter += u.Now
	}
	if u.Why == "" && free < u.Needs {
		u.Why = fmt.Sprintf("needs %s free, %s more than there is", Bytes(u.Needs), Bytes(u.Needs-free))
	}
	u.Fits = u.Why == ""
	u.Tight = u.Fits && u.FreeAfter < tightSpace
}

// PackedImages lists archived Docker images and what loading them takes.
func (e Env) PackedImages() []Unpack {
	var out []Unpack
	for _, d := range e.dockerImages() {
		u := Unpack{Path: strings.Join(d.Tags, ", "), ID: dockerID("archived", d.ID), How: "docker", Now: d.Packed, Unpacked: d.Disk, Needs: d.Disk + margin}
		u.judge(FreeSpace(e.Home), true)
		out = append(out, u)
	}
	return out
}

// Compressed lists everything that is compressed now.
func (e Env) Compressed(ctx context.Context) ([]Unpack, error) {
	items, err := e.Scan(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := []Unpack{}
	for _, it := range items {
		if u, ok := e.Unpacking(it); ok {
			out = append(out, u)
		}
	}
	return append(out, e.PackedImages()...), nil
}

// FitAll runs through several, one after another: how many fit, and the space
// left after those.
func FitAll(list []Unpack) (fit int, after int64) {
	for i, u := range list {
		if i == 0 {
			after = u.Free
		}
		if (u.Why == "" || u.Free < u.Needs) && after >= u.Needs {
			after += u.FreeAfter - u.Free
			fit++
		}
	}
	return fit, after
}

func sameDisk(a, b string) bool {
	dev := func(p string) (uint64, bool) {
		p = existingParent(p)
		info, err := os.Stat(p)
		if err != nil {
			return 0, false
		}
		return statFile(p, info).id.dev, true
	}
	x, ok := dev(a)
	y, ok2 := dev(b)
	return ok && ok2 && x == y
}

// expand turns files the disk keeps compressed back into plain ones, in
// batches, with a check for builds before each. The lock is held.
func (e Env) expand(ctx context.Context, c Cache) error {
	if err := safeRoot(e, c.Path); err != nil {
		return err
	}
	b, err := backendFor(c.Path)
	if err != nil {
		return err
	}
	x, ok := b.(expander)
	if !ok {
		return errNoExpand
	}
	if why := BusyReason(c); why != "" {
		return errors.New("busy: " + why)
	}
	if recent(newest(c.Path)) {
		return errors.New("busy: " + writtenNow)
	}
	var files []string
	var grows, largest int64
	linked := map[fileID]bool{}
	err = filepath.WalkDir(c.Path, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		info, err := infoOf(path, d)
		if err != nil {
			return nil
		}
		st := statFile(path, info)
		if !st.compressed || !ownedByMe(st) || linked[st.id] {
			return nil
		}
		linked[st.id] = true
		files = append(files, path)
		grows += max(0, info.Size()-st.allocated) + 4096
		largest = max(largest, info.Size())
		return ctx.Err()
	})
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("%s is not compressed", c.Path)
	}
	if free, err := freeSpace(c.Path); err != nil {
		return err
	} else if need := grows + largest + margin; free < need {
		return fmt.Errorf("not enough free space: need %s, have %s", Bytes(need), Bytes(free))
	}
	// First, or the background job would compress what is done already.
	if err := e.dropMode(c.Path); err != nil {
		return err
	}
	failed := 0
	progressOf(ctx).Begin("unpacking", int64(len(files)))
	for batch := range slices.Chunk(files, batchSize) {
		if why := BusyReason(c); why != "" {
			return errors.New("busy: stopped part way, which is safe: " + why)
		}
		n, err := x.Expand(ctx, batch)
		progressOf(ctx).add(int64(len(batch)))
		if failed += n; err != nil {
			return err
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d files stayed compressed; they still work", failed)
	}
	return nil
}

func (e Env) dropMode(path string) error {
	c, err := e.Load()
	if err != nil {
		return err
	}
	if _, ok := c.Modes[path]; !ok {
		return nil
	}
	delete(c.Modes, path)
	return e.Save(c)
}

// archivedItems lists archives without reading their full file lists again,
// which are large.
func (e Env) archivedItems(c Config) []Item {
	files, _ := filepath.Glob(filepath.Join(e.StateDir, "archives", "*.json"))
	if len(files) == 0 {
		return nil
	}
	known := e.loadMeasured()
	var out []Item
	learned := false
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil {
			continue
		}
		h := fnv.New64a()
		fmt.Fprint(h, info.Size(), info.ModTime().UnixNano())
		if old, ok := known[f]; !ok || old.Mark != h.Sum64() || old.Item.Path == "" {
			it, err := summary(f, c)
			if err != nil {
				continue
			}
			known[f] = measured{At: time.Now(), Mark: h.Sum64(), Item: it}
			learned = true
		}
		it := known[f].Item
		it.Mode = c.Modes[it.Path]
		out = append(out, it)
	}
	if learned {
		_ = writeJSON(e.measuredFile(), known)
	}
	return out
}
