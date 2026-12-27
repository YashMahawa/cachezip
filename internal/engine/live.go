package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Where the disk cannot compress by itself, a cache can be used from read-only
// SquashFS images with an ordinary folder on top for new writes:
//
//	<cache>          fuse-overlayfs mount the build tools see
//	live/<id>/up     what was written since
//	live/<id>/N.d    an earlier "up", waiting to be compressed
//	live/<id>/N.sqfs compressed layers, mounted at N.m
//
// state.json lists the layers, newest first, and is the only truth. Every
// layer change writes it after the new layer is checked and before the old one
// is deleted, so an interruption never loses anything.

type liveState struct {
	Cache   Cache     `json:"cache"`
	Layers  []string  `json:"layers"`
	Next    int       `json:"next"`
	Logical int64     `json:"logical_bytes"`
	Files   int       `json:"files"`
	Since   time.Time `json:"since"`
	Mode    uint32    `json:"mode"` // of the folder itself; the mount shows that of "up"
}

// Live describes a cache in use from compressed layers.
type Live struct {
	Mounted bool  `json:"mounted"`
	Layers  int   `json:"layers"`
	New     int64 `json:"uncompressed_bytes"` // written since the last pass
}

const (
	maxLayers = 4        // more would slow every lookup; they are merged
	packWorth = 32 << 20 // the background job leaves less than this alone
	notice    = "NOT-MOUNTED-run-cachezip-mount"
)

// livePackages is what to install; tests and other systems never get that far.
const livePackages = "squashfs-tools squashfuse fuse-overlayfs"

func liveReady() error {
	if runtime.GOOS != "linux" {
		return errors.New("this disk cannot keep files compressed; archive it instead")
	}
	for _, t := range []string{"mksquashfs", "squashfuse_ll", "fuse-overlayfs", "fusermount3"} {
		if _, err := exec.LookPath(t); err != nil {
			if cmd := installCommand(); cmd != "" {
				return errors.New("needs a few packages: " + cmd)
			}
			return errors.New("needs " + livePackages + " (install them with your package manager)")
		}
	}
	return nil
}

// mountBackend marks folders served from compressed layers.
type mountBackend struct{}

func (mountBackend) Name() string  { return "compressed mount" }
func (mountBackend) Since() bool   { return false }
func (mountBackend) InPlace() bool { return false }
func (mountBackend) Compress(context.Context, []string) (int, error) {
	return 0, errors.New("not used file by file")
}

// UsesMount reports whether keeping path compressed means the mount, whose
// trade-offs an interface should explain first.
func UsesMount(path string) bool {
	b, err := backendFor(path)
	_, ok := b.(mountBackend)
	return err == nil && ok
}

func (e Env) liveDir(path string) string {
	return filepath.Join(e.StateDir, "live", filepath.Base(e.archiveBase(filepath.Clean(path))))
}

func (e Env) live(path string) (liveState, bool) {
	var s liveState
	err := readJSON(filepath.Join(e.liveDir(path), "state.json"), &s)
	return s, err == nil && s.Cache.Path == filepath.Clean(path)
}

// IsLive reports whether path is already in use from compressed layers.
func (e Env) IsLive(path string) bool { _, ok := e.live(path); return ok }

func (e Env) saveLive(s liveState) error {
	d := e.liveDir(s.Cache.Path)
	if err := writeJSON(filepath.Join(d, "state.json"), s); err != nil {
		return err
	}
	syncDir(d)
	return nil
}

func (e Env) lives() []liveState {
	files, _ := filepath.Glob(filepath.Join(e.StateDir, "live", "*", "state.json"))
	var out []liveState
	for _, f := range files {
		var s liveState
		if readJSON(f, &s) == nil && s.Cache.Path != "" {
			out = append(out, s)
		}
	}
	return out
}

func (e Env) liveItem(s liveState) Item {
	d := e.liveDir(s.Cache.Path)
	it := Item{Cache: s.Cache, Logical: s.Logical, Files: s.Files, LastActive: s.Since, Live: &Live{Mounted: mounted(s.Cache.Path), Layers: len(s.Layers)}}
	for _, l := range s.Layers {
		n := sizeOf(filepath.Join(d, l))
		it.Size += n
		if strings.HasSuffix(l, ".d") {
			it.Live.New += n
		}
	}
	up := filepath.Join(d, "up")
	n := sizeOf(up)
	it.Size += n
	it.Live.New += n
	if n > 0 { // an empty one only says when it was made
		if t := newest(up); t.After(it.LastActive) {
			it.LastActive = t
		}
	}
	return it
}

// mounted reads the kernel's table, which also lists mounts whose helper died.
func mounted(path string) bool {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	want := strings.NewReplacer(`\`, `\134`, " ", `\040`, "\t", `\011`, "\n", `\012`).Replace(filepath.Clean(path))
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) > 4 && f[4] == want {
			return true
		}
	}
	return false
}

func tool(ctx context.Context, name string, args ...string) error {
	// Inside the scheduled job, helpers would inherit its low priority and die
	// with it, so the service manager starts them instead.
	if os.Getenv("INVOCATION_ID") != "" && (name == "squashfuse_ll" || name == "fuse-overlayfs") {
		if run, err := exec.LookPath("systemd-run"); err == nil {
			if bin, err := exec.LookPath(name); err == nil {
				args = append([]string{"--user", "--quiet", "--collect", "--service-type=forking", "--", bin}, args...)
				name = run
			}
		}
	}
	c := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	c.WaitDelay = 5 * time.Second
	if err := c.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return fmt.Errorf("%s: %w: %s", filepath.Base(name), err, strings.TrimSpace(out.String()))
	}
	return nil
}

func unmount(path string) error {
	if !mounted(path) {
		return nil
	}
	if err := tool(context.Background(), "fusermount3", "-u", path); err != nil {
		return fmt.Errorf("busy: %s is in use: %w", path, err)
	}
	return nil
}

// layerPath is where a layer can be read, mounting its image if needed.
func layerPath(ctx context.Context, d, layer string) (string, error) {
	name, image := strings.CutSuffix(layer, ".sqfs")
	if !image {
		return filepath.Join(d, layer), nil
	}
	at := filepath.Join(d, name+".m")
	if mounted(at) {
		if _, err := os.ReadDir(at); err == nil {
			return at, nil
		}
		if err := tool(ctx, "fusermount3", "-uz", at); err != nil { // its helper died
			return "", err
		}
	}
	if err := os.MkdirAll(at, 0o700); err != nil {
		return "", err
	}
	return at, tool(ctx, "squashfuse_ll", filepath.Join(d, layer), at)
}

// overlay mounts layers at path. Without up it is read-only.
func overlay(ctx context.Context, d string, layers []string, path string, writable bool) error {
	if strings.ContainsAny(d, ":,\\") {
		return fmt.Errorf("%s cannot be used in a mount option", d)
	}
	var lower []string
	for _, l := range layers {
		p, err := layerPath(ctx, d, l)
		if err != nil {
			return err
		}
		lower = append(lower, p)
	}
	opts := "lowerdir=" + strings.Join(lower, ":")
	if writable {
		if err := os.MkdirAll(filepath.Join(d, "work"), 0o700); err != nil {
			return err
		}
		opts += ",upperdir=" + filepath.Join(d, "up") + ",workdir=" + filepath.Join(d, "work")
	}
	return tool(ctx, "fuse-overlayfs", "-o", opts, path)
}

// mountLive makes the cache usable. The folder underneath stays read-only, so
// a build that runs while it is not mounted stops with an error instead of
// quietly building everything again.
func (e Env) mountLive(ctx context.Context, s liveState) error {
	path := s.Cache.Path
	if mounted(path) {
		if _, err := os.ReadDir(path); err == nil {
			return nil
		}
		if err := tool(ctx, "fusermount3", "-uz", path); err != nil {
			return err
		}
	}
	if err := e.fixShelf(s); err != nil {
		return err
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	under, err := os.Open(path)
	if err != nil {
		return err
	}
	defer under.Close()
	names, err := under.Readdirnames(-1)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(names, func(n string) bool { return n != notice }) {
		return fmt.Errorf("%s has files in it that were written while it was not mounted; move them away first", path)
	}
	if err := under.Chmod(0o755); err != nil {
		return err
	}
	if len(names) == 0 {
		os.WriteFile(filepath.Join(path, notice), nil, 0o444)
	}
	up := filepath.Join(e.liveDir(path), "up")
	if !exists(up) {
		if err := os.MkdirAll(up, 0o700); err != nil {
			return err
		}
		// Its time shows as the cache's own, and nothing was built just now.
		if !s.Since.IsZero() {
			_ = os.Chtimes(up, s.Since, s.Since)
		}
	}
	if err := os.Chmod(up, fs.FileMode(s.Mode)&modeBits|0o700); err != nil {
		return err
	}
	err = overlay(ctx, e.liveDir(path), s.Layers, path, true)
	if err == nil && !mounted(path) {
		err = errors.New("the mount did not appear")
	}
	return errors.Join(err, under.Chmod(0o555)) // the folder below, not the mount
}

// MountAll brings back every compressed cache that is not mounted, as after a
// restart. It returns the first problem but tries them all.
func (e Env) MountAll(ctx context.Context) ([]string, error) {
	var done []string
	var first error
	for _, s := range e.lives() {
		if mounted(s.Cache.Path) {
			if _, err := os.ReadDir(s.Cache.Path); err == nil {
				continue
			}
		}
		unlock, err := e.lock()
		if err == nil {
			err = e.mountLive(ctx, s)
			unlock()
		}
		if err != nil {
			first = cmpErr(first, fmt.Errorf("%s: %w", s.Cache.Path, err))
			continue
		}
		done = append(done, s.Cache.Path)
	}
	return done, first
}

func cmpErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// removeMountpoint deletes the unmounted folder a live cache sits on.
// putBack replaces an unused mount point by the folder kept in from.
func putBack(from, path string) error {
	if err := removeMountpoint(path); err != nil {
		return err
	}
	return os.Rename(from, path)
}

// recreated reports that path is a folder with files of its own.
func recreated(path string) bool {
	if mounted(path) {
		return false
	}
	entries, _ := os.ReadDir(path)
	return slices.ContainsFunc(entries, func(en fs.DirEntry) bool { return en.Name() != notice })
}

func removeMountpoint(path string) error {
	if mounted(path) {
		return fmt.Errorf("%s is still mounted", path)
	}
	if !exists(path) {
		return nil
	}
	if err := os.Chmod(path, 0o755); err != nil {
		return err
	}
	os.Remove(filepath.Join(path, notice))
	return os.Remove(path) // refuses if anything else is in it
}

// dropLive unmounts and deletes the layers. state.json goes first.
func dropLive(d string) error {
	os.Remove(filepath.Join(d, "state.json"))
	at, _ := filepath.Glob(filepath.Join(d, "*.m"))
	for _, m := range append(at, filepath.Join(d, "all")) {
		if err := unmount(m); err != nil {
			return err
		}
	}
	return removeTree(d)
}

// image packs a folder. Hard-linked names are stored as files of their own, which
// costs nothing as equal contents are kept once: fuse-overlayfs before 1.14 mixes
// up linked names, and then serves files with a wrong length.
func (e Env) image(ctx context.Context, src, dest string) error {
	c, err := e.Load()
	if err != nil {
		return err
	}
	level := map[string]string{"fast": "3", "small": "18"}[c.Strength]
	if level == "" {
		level = "9"
	}
	os.Remove(dest)
	return tool(ctx, "mksquashfs", src, dest, "-comp", "zstd", "-Xcompression-level", level, "-noappend", "-quiet", "-no-progress", "-no-hardlinks",
		"-mem", "256M", "-processors", fmt.Sprint(max(1, min(4, runtime.NumCPU()/2))))
}

// sameContent checks that b holds exactly what a does. SquashFS keeps whole seconds.
func sameContent(ctx context.Context, a, b string) error {
	count := func(root string) (n int, err error) {
		err = filepath.WalkDir(root, func(string, fs.DirEntry, error) error { n++; return nil })
		return
	}
	n := 0
	bufA, bufB := make([]byte, 256<<10), make([]byte, 256<<10)
	err := filepath.WalkDir(a, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n++
		rel, _ := filepath.Rel(a, p)
		q := filepath.Join(b, rel)
		x, err := os.Lstat(p)
		if err != nil {
			return err
		}
		y, err := os.Lstat(q)
		if err != nil {
			return err
		}
		if x.Mode() != y.Mode() && rel != "." || x.Mode().IsRegular() && (x.Size() != y.Size() || x.ModTime().Unix() != y.ModTime().Unix()) {
			return fmt.Errorf("%s differs in the copy", rel)
		}
		if x.Mode()&fs.ModeSymlink != 0 {
			l, _ := os.Readlink(p)
			m, err := os.Readlink(q)
			if err != nil || l != m {
				return fmt.Errorf("%s differs in the copy", rel)
			}
		}
		if !x.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		g, err := os.Open(q)
		if err != nil {
			return err
		}
		defer g.Close()
		for {
			i, e1 := io.ReadFull(f, bufA)
			progressOf(ctx).add(int64(i))
			j, e2 := io.ReadFull(g, bufB)
			if i != j || !bytes.Equal(bufA[:i], bufB[:j]) {
				return fmt.Errorf("%s differs in the copy", rel)
			}
			if e1 != nil || e2 != nil {
				if done(e1) && done(e2) {
					return nil
				}
				return errors.Join(e1, e2)
			}
		}
	})
	if err != nil {
		return err
	}
	if m, err := count(b); err != nil || m != n {
		return fmt.Errorf("the copy has %d entries, not %d", m, n)
	}
	return nil
}

func done(err error) bool { return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) }

// startLive turns a plain folder into a compressed one. The lock is held.
func (e Env) startLive(ctx context.Context, c Cache) (r Result, err error) {
	path := filepath.Clean(c.Path)
	c.Path = path
	aside, d := path+suffixAside, e.liveDir(path)
	if exists(aside) {
		return r, fmt.Errorf("%s is left over; check it before continuing", aside)
	}
	before, err := inventory(path)
	if err != nil {
		return r, err
	}
	if why := justWritten(before); why != "" {
		return r, errors.New("busy: " + why)
	}
	s := liveState{Cache: c, Layers: []string{"1.sqfs"}, Next: 2}
	for _, en := range before {
		if en.Path == "." {
			s.Mode = en.Mode
		}
		if t := time.Unix(0, en.MTime); t.After(s.Since) {
			s.Since = t // when it was last built, not when it was compressed
		}
		s.Logical += en.Size
		if en.Type == "h" { // every name becomes a file
			if info, err := os.Lstat(filepath.Join(path, filepath.FromSlash(en.Path))); err == nil {
				s.Logical += info.Size()
			}
		}
		if en.Type == "f" {
			s.Files++
		}
	}
	if err := dropLive(d); err != nil { // left by an interrupted start
		return r, err
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return r, err
	}
	if free, err := freeSpace(d); err != nil {
		return r, err
	} else if free < s.Logical+margin {
		return r, fmt.Errorf("not enough free space: need up to %s, have %s", Bytes(s.Logical+margin), Bytes(free))
	}
	moved := false
	defer func() {
		if err == nil {
			return
		}
		if moved {
			err = errors.Join(err, e.recover())
			if exists(aside) && recreated(path) {
				err = fmt.Errorf("busy: a build made a new %s at that moment; the old one is kept as %s and listed under suggestions (%w)", path, aside, err)
			}
		} else {
			dropLive(d)
		}
	}()
	progressOf(ctx).Begin("packing", 0)
	if err := e.image(ctx, path, filepath.Join(d, "1.sqfs")); err != nil {
		return r, err
	}
	at, err := layerPath(ctx, d, "1.sqfs")
	if err != nil {
		return r, err
	}
	progressOf(ctx).Begin("checking", s.Logical)
	if err := sameContent(ctx, path, at); err != nil {
		return r, fmt.Errorf("checking the compressed copy: %w", err)
	}
	if err := commit(d); err != nil {
		return r, err
	}
	step("live image checked")
	if err := e.journal(pending{Op: "live", Path: path}); err != nil {
		return r, err
	}
	moved = true
	if err := os.Rename(path, aside); err != nil {
		return r, fmt.Errorf("cannot move the folder aside (in use?): %w", err)
	}
	held := c
	held.Path = aside
	if why := BusyReason(held); why != "" {
		return r, errors.New("busy: " + why)
	}
	if after, err := inventory(aside); err != nil {
		return r, err
	} else if !sameTree(before, after) {
		return r, errors.New("busy: files changed while compressing")
	}
	if err := e.mountLive(ctx, s); err != nil {
		return r, err
	}
	if err := e.saveLive(s); err != nil {
		return r, err
	}
	step("live mounted")
	if err := e.journal(pending{Op: "live", Path: path, Commit: true}); err != nil {
		return r, err
	}
	r = Result{Files: s.Files, Before: sizeOf(aside), After: sizeOf(filepath.Join(d, "1.sqfs"))}
	if err := removeTree(aside); err != nil {
		return r, err
	}
	e.done()
	return r, nil
}

// remount swaps the layer list. It fails, changing nothing, while anything has
// the folder open: the kernel itself refuses to unmount it.
func (e Env) remount(ctx context.Context, s *liveState, layers []string, shelve bool) error {
	d := e.liveDir(s.Cache.Path)
	if err := unmount(s.Cache.Path); err != nil {
		return err
	}
	old := *s
	s.Layers = layers
	if shelve {
		// Saved first: a crash leaves the new layer name pointing at nothing,
		// which fixShelf completes.
		name := fmt.Sprintf("%d.d", s.Next)
		s.Next++
		s.Layers = append([]string{name}, layers...)
		if err := e.saveLive(*s); err != nil {
			*s = old
			return errors.Join(err, e.mountLive(ctx, *s))
		}
		if err := os.Rename(filepath.Join(d, "up"), filepath.Join(d, name)); err != nil {
			*s = old
			return errors.Join(err, e.saveLive(*s), e.mountLive(ctx, *s))
		}
		if err := partLinks(filepath.Join(d, name)); err != nil {
			return errors.Join(err, e.mountLive(ctx, *s))
		}
	} else if err := e.saveLive(*s); err != nil {
		*s = old
		return errors.Join(err, e.mountLive(ctx, *s))
	}
	removeTree(filepath.Join(d, "work"))
	return e.mountLive(ctx, *s)
}

// fixShelf finishes shelving "up" if that was interrupted.
func (e Env) fixShelf(s liveState) error {
	d := e.liveDir(s.Cache.Path)
	if len(s.Layers) == 0 || !strings.HasSuffix(s.Layers[0], ".d") || exists(d, s.Layers[0]) || mounted(s.Cache.Path) {
		return nil
	}
	return os.Rename(filepath.Join(d, "up"), filepath.Join(d, s.Layers[0]))
}

// packLive compresses what was written since. The cache stays usable; it is
// only taken away for the moment each layer is swapped. The lock is held.
func (e Env) packLive(ctx context.Context, s liveState) (r Result, err error) {
	d := e.liveDir(s.Cache.Path)
	if err := e.mountLive(ctx, s); err != nil {
		return r, err
	}
	up := filepath.Join(d, "up")
	if fresh, _ := os.ReadDir(up); len(fresh) > 0 {
		if err := e.remount(ctx, &s, s.Layers, true); err != nil {
			return r, err
		}
	}
	step("live shelved")
	for i, l := range slices.Clone(s.Layers) {
		name, plain := strings.CutSuffix(l, ".d")
		if !plain {
			continue
		}
		src, img := filepath.Join(d, l), name+".sqfs"
		if err := e.image(ctx, src, filepath.Join(d, img)); err != nil {
			return r, err
		}
		if err := e.checkLayer(ctx, d, src, img); err != nil {
			return r, err
		}
		layers := slices.Clone(s.Layers)
		layers[i] = img
		if err := e.remount(ctx, &s, layers, false); err != nil {
			return r, err // the plain layer is still in use; the next run finishes
		}
		r.Before += sizeOf(src)
		r.After += sizeOf(filepath.Join(d, img))
		filepath.WalkDir(src, func(_ string, f fs.DirEntry, err error) error {
			if err == nil && f.Type().IsRegular() {
				r.Files++
			}
			return nil
		})
		if err := removeTree(src); err != nil {
			return r, err
		}
	}
	if len(s.Layers) > maxLayers {
		if err := e.mergeLive(ctx, &s); err != nil {
			return r, err
		}
	}
	return r, nil
}

func (e Env) checkLayer(ctx context.Context, d, src, img string) error {
	at, err := layerPath(ctx, d, img)
	if err != nil {
		return err
	}
	if err := sameContent(ctx, src, at); err != nil {
		return fmt.Errorf("checking the compressed copy: %w", err)
	}
	return commit(d)
}

// mergeLive folds all layers into one, dropping what builds have deleted.
func (e Env) mergeLive(ctx context.Context, s *liveState) error {
	d := e.liveDir(s.Cache.Path)
	all, img := filepath.Join(d, "all"), fmt.Sprintf("%d.sqfs", s.Next)
	if free, err := freeSpace(d); err != nil || free < s.Logical+margin {
		return err // more layers cost a little speed, not correctness
	}
	if err := unmount(all); err != nil {
		return err
	}
	if err := os.MkdirAll(all, 0o700); err != nil {
		return err
	}
	if err := overlay(ctx, d, s.Layers, all, false); err != nil {
		return err
	}
	err := e.image(ctx, all, filepath.Join(d, img))
	if err == nil {
		err = e.checkLayer(ctx, d, all, img)
	}
	if err = errors.Join(err, unmount(all)); err != nil {
		return err
	}
	old := s.Layers
	s.Next++
	if err := e.remount(ctx, s, []string{img}, false); err != nil {
		return err
	}
	for _, l := range old {
		m := filepath.Join(d, strings.TrimSuffix(l, ".sqfs")+".m")
		if unmount(m) == nil {
			os.Remove(m)
			os.Remove(filepath.Join(d, l))
		}
	}
	return nil
}

// stopLive copies the cache back into an ordinary folder. The lock is held.
func (e Env) stopLive(ctx context.Context, s liveState) error {
	path := s.Cache.Path
	tmp, up := path+suffixRestore, filepath.Join(e.liveDir(path), "up")
	if err := e.mountLive(ctx, s); err != nil {
		return err
	}
	if why := BusyReason(s.Cache); why != "" {
		return errors.New("busy: " + why)
	}
	stamp := treeStamp(up)
	entries, err := inventoryOf(path, false)
	if err != nil {
		return err
	}
	if why := justWritten(entries); why != "" {
		return errors.New("busy: " + why)
	}
	var need int64
	for _, en := range entries {
		need += en.Size + 4096
	}
	if free, err := freeSpace(filepath.Dir(path)); err != nil {
		return err
	} else if free < need+margin {
		return fmt.Errorf("not enough free space: need %s, have %s", Bytes(need+margin), Bytes(free))
	}
	if err := e.journal(pending{Op: "unlive", Path: path}); err != nil {
		return err
	}
	err = func() error {
		if err := removeTree(tmp); err != nil {
			return err
		}
		if err := makeDirs(tmp, entries); err != nil {
			return err
		}
		progressOf(ctx).Begin("unpacking", 2*(need-int64(len(entries))*4096)) // copied, then compared
		for _, en := range entries {
			if en.Type != "f" {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rel := filepath.FromSlash(en.Path)
			if err := copyFile(filepath.Join(path, rel), filepath.Join(tmp, rel)); err != nil {
				return err
			}
			progressOf(ctx).add(en.Size)
		}
		if err := finishTree(tmp, entries, true); err != nil {
			return err
		}
		if err := sameContent(ctx, path, tmp); err != nil {
			return fmt.Errorf("checking the copy: %w", err)
		}
		if err := commit(tmp); err != nil {
			return err
		}
		if err := unmount(path); err != nil {
			return err
		}
		if treeStamp(up) != stamp {
			return errors.New("busy: files changed while copying")
		}
		return e.journal(pending{Op: "unlive", Path: path, Commit: true})
	}()
	step("live copied back")
	return errors.Join(err, e.recover()) // finishes, or undoes and mounts again
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, restoredFile{out}.Close())
}

// treeStamp changes when anything in the tree does.
func treeStamp(root string) string {
	var n, size, last int64
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if i, err := d.Info(); err == nil {
			n++
			size += i.Size()
			last = max(last, i.ModTime().UnixNano())
		}
		return nil
	})
	return fmt.Sprint(n, size, last)
}

// recoverLive finishes or undoes an interrupted start or stop.
// partLinks gives every hard-linked name in a shelf its own file; see image.
func partLinks(dir string) error {
	return filepath.WalkDir(dir, func(p string, f fs.DirEntry, err error) error {
		if err != nil || !f.Type().IsRegular() {
			return err
		}
		info, err := f.Info()
		if err != nil || statFile(p, info).nlink < 2 {
			return err
		}
		if folder, err := os.Lstat(filepath.Dir(p)); err == nil {
			defer os.Chtimes(filepath.Dir(p), folder.ModTime(), folder.ModTime())
		}
		tmp := p + suffixRestore
		if err := copyFile(p, tmp); err != nil {
			os.Remove(tmp)
			return err
		}
		if err := errors.Join(os.Chmod(tmp, info.Mode()), os.Chtimes(tmp, info.ModTime(), info.ModTime()), os.Rename(tmp, p)); err != nil {
			os.Remove(tmp)
			return err
		}
		return nil
	})
}

func (e Env) recoverLive(p pending) error {
	aside, tmp, d := p.Path+suffixAside, p.Path+suffixRestore, e.liveDir(p.Path)
	switch {
	case p.Op == "live" && p.Commit:
		return removeTree(aside)
	case p.Op == "live":
		if exists(aside) {
			if err := unmount(p.Path); err != nil {
				return err
			}
			// A build may have made a new folder in the instant the old one was
			// away. Both are kept, and the old one is offered under Suggestions.
			if err := putBack(aside, p.Path); err != nil && !recreated(p.Path) {
				return err
			}
		}
		return dropLive(d)
	case !p.Commit:
		if err := removeTree(tmp); err != nil {
			return err
		}
		if s, ok := e.live(p.Path); ok {
			return e.mountLive(context.Background(), s)
		}
		return nil
	}
	if exists(tmp) {
		if err := unmount(p.Path); err != nil {
			return err
		}
		if err := putBack(tmp, p.Path); err != nil {
			if !recreated(p.Path) || exists(aside) {
				return err
			}
			if err := os.Rename(tmp, aside); err != nil {
				return err
			}
		}
		syncDir(filepath.Dir(p.Path))
	}
	return dropLive(d)
}

// deleteLive removes the cache and its layers for good. The lock is held.
func (e Env) deleteLive(s liveState) error {
	if err := unmount(s.Cache.Path); err != nil {
		return err
	}
	if err := dropLive(e.liveDir(s.Cache.Path)); err != nil {
		return err
	}
	return removeMountpoint(s.Cache.Path)
}
