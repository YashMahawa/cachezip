package engine

import (
	"context"
	"io"
	"io/fs"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Item is a cache with its measurements, as shown to users and agents.
type Item struct {
	Cache
	Mode       string    `json:"mode,omitempty"`
	Archived   bool      `json:"archived,omitempty"`
	Size       int64     `json:"size_bytes"`    // on disk now
	Logical    int64     `json:"logical_bytes"` // sum of file sizes
	Saving     int64     `json:"estimated_saving_bytes"`
	Shared     int64     `json:"shared_outside_bytes,omitempty"`
	DiskSaves  int64     `json:"disk_compression_saves_bytes,omitempty"` // by APFS or NTFS, now
	Unpacked   int64     `json:"unpacked_bytes,omitempty"`               // archives: on disk once restored
	Largest    int64     `json:"largest_file_bytes,omitempty"`
	Files      int       `json:"files"`
	LastActive time.Time `json:"last_active"`
	ActiveDays int       `json:"active_days_30"`
	Usage      string    `json:"usage"`
	MeasuredAt time.Time `json:"measured_at,omitzero"`       // when the sizes were read
	Live       *Live     `json:"compressed_mount,omitempty"` // in use from compressed layers
}

type sample struct {
	path string
	key  float64
}

const (
	samples   = 32
	sampleLen = 64 << 10
)

// Measure walks one cache: size on disk, newest write, and a sampled compression estimate.
func Measure(ctx context.Context, c Cache) (Item, error) {
	it := Item{Cache: c}
	links := map[fileID]*linkCount{}
	var picks []sample // size-weighted reservoir
	var plain int64
	err := filepath.WalkDir(c.Path, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.ModTime().After(it.LastActive) {
			it.LastActive = info.ModTime()
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		st := statFile(path, info)
		if st.nlink > 1 {
			if l := links[st.id]; l != nil {
				l.seen++
				return nil
			}
			links[st.id] = &linkCount{total: st.nlink, seen: 1, bytes: st.allocated}
		}
		it.Files++
		it.Size += st.allocated
		it.Logical += info.Size()
		it.Largest = max(it.Largest, info.Size())
		if st.compressed {
			it.DiskSaves += max(0, (info.Size()+4095)&^4095-st.allocated)
		}
		if !st.compressed && info.Size() > 4096 {
			plain += st.allocated
			key := math.Pow(rand.Float64(), 1/float64(st.allocated+1))
			if len(picks) < samples {
				picks = append(picks, sample{path, key})
			} else if i := minSample(picks); key > picks[i].key {
				picks[i] = sample{path, key}
			}
		}
		return nil
	})
	if err != nil {
		return it, err
	}
	for _, l := range links {
		if l.total > l.seen {
			it.Shared += l.bytes
		}
	}
	it.Saving = int64(float64(max(plain-it.Shared, 0)) * (1 - ratio(picks)))
	return it, nil
}

type linkCount struct {
	total, seen uint64
	bytes       int64
}

func minSample(s []sample) int {
	m := 0
	for i := range s {
		if s[i].key < s[m].key {
			m = i
		}
	}
	return m
}

// ratio is the mean compressed/original size over the sampled file heads.
func ratio(picks []sample) float64 {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1),
		zstd.WithWindowSize(sampleLen), zstd.WithLowerEncoderMem(true))
	if err != nil || len(picks) == 0 {
		return 1
	}
	defer enc.Close()
	buf := make([]byte, sampleLen)
	var out []byte
	var sum float64
	n := 0
	for _, p := range picks {
		f, err := os.Open(p.path)
		if err != nil {
			continue
		}
		read, _ := io.ReadFull(f, buf)
		f.Close()
		if read > 0 {
			out = enc.EncodeAll(buf[:read], out[:0])
			sum += min(float64(len(out))/float64(read), 1)
			n++
		}
	}
	if n == 0 {
		return 1
	}
	return sum / float64(n)
}

// newestSource is the latest edit or commit in the project, ignoring caches. Access times are never used.
func newestSource(project string) time.Time {
	var newest time.Time
	note := func(p string) {
		if i, err := os.Lstat(p); err == nil && i.ModTime().After(newest) {
			newest = i.ModTime()
		}
	}
	note(filepath.Join(project, ".git", "index"))
	note(filepath.Join(project, ".git", "logs", "HEAD"))
	n := 0
	filepath.WalkDir(project, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != project && slices.Contains([]string{".git", "target", "node_modules", "build", ".gradle", ".venv", "venv", "worktrees", ".worktrees"}, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		note(path)
		if n++; n > 20000 {
			return fs.SkipAll
		}
		return nil
	})
	return newest
}

type history struct {
	Days map[string][]string `json:"days"` // cache path -> distinct active dates
}

type snapshot struct {
	Time  time.Time `json:"time"`
	Items []Item    `json:"items"`
}

// Cached returns the last scan so interfaces can show something at once.
func (e Env) Cached() ([]Item, time.Time) {
	var s snapshot
	_ = readJSON(filepath.Join(e.StateDir, "scan.json"), &s)
	c, _ := e.Load()
	for i := range s.Items {
		s.Items[i].Mode = c.Modes[s.Items[i].Path]
	}
	return s.Items, s.Time
}

// Inspect measures one cache, archived or not.
func (e Env) Inspect(ctx context.Context, path string) (Item, error) {
	c, err := e.Load()
	if err != nil {
		return Item{}, err
	}
	path = filepath.Clean(path)
	for _, it := range e.archivedItems(c) {
		if it.Path == path {
			return it, nil
		}
	}
	cache, err := e.Lookup(path)
	if err != nil {
		return Item{}, err
	}
	var it Item
	if s, ok := e.live(cache.Path); ok {
		it = e.liveItem(s)
	} else if it, err = Measure(ctx, cache); err != nil {
		return it, err
	}
	if cache.Project != "" {
		if t := newestSource(cache.Project); t.After(it.LastActive) {
			it.LastActive = t
		}
	}
	var h history
	_ = readJSON(filepath.Join(e.StateDir, "history.json"), &h)
	it.ActiveDays = len(h.Days[it.Path])
	it.Usage, it.Mode = usage(it), c.Modes[it.Path]
	return it, nil
}

// Scan finds every cache, including archived ones, and measures those that
// changed since the last scan.
func (e Env) Scan(ctx context.Context, progress func(string)) ([]Item, error) {
	return e.scan(ctx, false, progress)
}

// Rescan measures everything again.
func (e Env) Rescan(ctx context.Context, progress func(string)) ([]Item, error) {
	return e.scan(ctx, true, progress)
}

func (e Env) scan(ctx context.Context, fresh bool, progress func(string)) ([]Item, error) {
	c, err := e.Load()
	if err != nil {
		return nil, err
	}
	if unlock, err := e.lock(); err == nil { // finishes anything interrupted
		unlock()
	}
	var h history
	_ = readJSON(filepath.Join(e.StateDir, "history.json"), &h)
	if h.Days == nil {
		h.Days = map[string][]string{}
	}
	known, kept := e.loadMeasured(), map[string]measured{}
	reuse := time.Duration(c.ReuseMinutes) * time.Minute
	if fresh {
		reuse = 0
	}
	var items []Item
	live := map[string]bool{}
	sources := map[string]time.Time{}
	cutoff := time.Now().AddDate(0, 0, -30).Format(time.DateOnly)
	for _, cache := range Detect(e, c) {
		if progress != nil {
			progress(cache.Path)
		}
		var it Item
		if s, ok := e.live(cache.Path); ok {
			it = e.liveItem(s)
		} else {
			m, err := measureOr(ctx, cache, known[cache.Path], reuse)
			if err != nil {
				return nil, err
			}
			kept[cache.Path], it = m, m.Item
		}
		if cache.Project != "" {
			t, ok := sources[cache.Project]
			if !ok {
				t = newestSource(cache.Project)
				sources[cache.Project] = t
			}
			if t.After(it.LastActive) {
				it.LastActive = t
			}
		}
		days := slices.DeleteFunc(h.Days[it.Path], func(d string) bool { return d < cutoff })
		if d := it.LastActive.Format(time.DateOnly); d >= cutoff && !slices.Contains(days, d) {
			days = append(days, d)
		}
		h.Days[it.Path] = days
		it.ActiveDays = len(days)
		it.Usage = usage(it)
		it.Mode = c.Modes[it.Path]
		live[it.Path] = true
		items = append(items, it)
	}
	for _, s := range e.lives() { // not mounted, so not detected
		if !live[s.Cache.Path] {
			it := e.liveItem(s)
			it.Mode, it.Usage = c.Modes[it.Path], usage(it)
			items = append(items, it)
		}
	}
	for _, it := range e.archivedItems(c) {
		if !live[it.Path] {
			items = append(items, it)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Size > items[j].Size })
	_ = writeJSON(filepath.Join(e.StateDir, "history.json"), h)
	e.saveMeasured(kept)
	_ = writeJSON(filepath.Join(e.StateDir, "scan.json"), snapshot{time.Now(), items})
	return items, nil
}

func usage(it Item) string {
	switch age := time.Since(it.LastActive); {
	case it.ActiveDays >= 5:
		return "frequent"
	case age < 3*24*time.Hour:
		return "active"
	case age < 30*24*time.Hour:
		return "recent"
	default:
		return "old"
	}
}
