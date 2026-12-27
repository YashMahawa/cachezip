package engine

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"time"
)

// Result of compressing one cache in place.
type Result struct {
	Files   int   `json:"files"`
	Failed  int   `json:"failed"`
	Skipped int   `json:"skipped_hard_linked"`
	Before  int64 `json:"before_bytes"`
	After   int64 `json:"after_bytes"`
}

// backend is the filesystem-specific half of transparent compression.
type backend interface {
	Name() string
	// Compress handles one batch and returns how many files failed.
	Compress(ctx context.Context, files []string) (int, error)
	// Since reports whether files already handled must be tracked by time,
	// because the filesystem does not show which are compressed.
	Since() bool
	// InPlace reports that the inode is kept, so hard links survive.
	InPlace() bool
}

var backendFor = platformBackend

// CanCompress names the method available for path, or explains why there is none.
func CanCompress(path string) (string, error) {
	b, err := backendFor(path)
	if err != nil {
		return "", err
	}
	return b.Name(), nil
}

const batchSize = 100

// settle keeps fresh output of a just-finished build untouched.
var settle = time.Duration(-1)

// Compress compresses files not yet compressed, rechecking for builds between batches.
// Running it again picks up what builds have written since.
func (e Env) Compress(ctx context.Context, c Cache, progress func(done, total int)) (Result, error) {
	var r Result
	if err := safeRoot(e, c.Path); err != nil {
		return r, err
	}
	b, err := backendFor(c.Path)
	if err != nil {
		return r, err
	}
	unlock, err := e.lock()
	if err != nil {
		return r, err
	}
	defer unlock()
	defer e.forget(c.Path)
	s, isLive := e.live(c.Path)
	if why := BusyReason(c); why != "" {
		return r, errors.New("busy: " + why)
	}
	if isLive {
		return e.packLive(ctx, s)
	}
	if _, ok := b.(mountBackend); ok {
		return e.startLive(ctx, c)
	}
	marks := map[string]int64{}
	markFile := filepath.Join(e.StateDir, "compressed.json")
	_ = readJSON(markFile, &marks)
	var since int64
	if b.Since() {
		since = marks[c.Path]
	}
	started := time.Now()
	wait := settle
	if wait < 0 {
		conf, err := e.Load()
		if err != nil {
			return r, err
		}
		wait = time.Duration(conf.SettleMinutes) * time.Minute
	}

	var files []string
	sizes := map[string]int64{}
	deferred := false
	linked := map[fileID]bool{}
	err = filepath.WalkDir(c.Path, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		info, err := infoOf(path, d)
		if err != nil || info.Size() <= 4096 {
			return nil
		}
		st := statFile(path, info)
		switch {
		case st.compressed || st.changed <= since || !ownedByMe(st):
		case st.nlink > 1 && !b.InPlace():
			r.Skipped++ // replacing one name would split the link
		case st.nlink > 1 && linked[st.id]: // already queued under another name
		case time.Since(info.ModTime()) < wait:
			deferred = true
		default:
			linked[st.id] = true
			files = append(files, path)
			sizes[path] = st.allocated
		}
		return ctx.Err()
	})
	if err != nil {
		return r, err
	}
	progressOf(ctx).Begin("compressing", int64(len(files)))
	for start := 0; start < len(files); start += batchSize {
		if why := BusyReason(c); why != "" {
			return r, errors.New("stopped: " + why)
		}
		batch := files[start:min(start+batchSize, len(files))]
		failed, err := b.Compress(ctx, batch)
		if err != nil {
			return r, err
		}
		r.Failed += failed
		r.Files += len(batch) - failed
		for _, f := range batch {
			r.Before += sizes[f]
			r.After += allocatedNow(f, sizes[f])
		}
		progressOf(ctx).add(int64(len(batch)))
		if progress != nil {
			progress(start+len(batch), len(files))
		}
	}
	if b.Since() && !deferred && r.Failed == 0 {
		marks[c.Path] = started.UnixNano()
		return r, writeJSON(markFile, marks)
	}
	return r, nil
}
