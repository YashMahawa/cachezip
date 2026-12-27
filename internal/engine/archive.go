package engine

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	suffixAside   = ".cachezip-old"
	suffixRestore = ".cachezip-restoring"
	margin        = 256 << 20
)

// Manifest describes one archive. It is written only once every segment is verified.
type Manifest struct {
	Cache    Cache     `json:"cache"`
	Created  time.Time `json:"created"`
	Bytes    int64     `json:"bytes"`
	Packed   int64     `json:"packed_bytes"`
	Segments int       `json:"segments"`
	// Consumed counts segments an in-place restore has unpacked and may have
	// deleted. Once above zero, the half-restored folder holds the only copy.
	Consumed int     `json:"consumed,omitempty"`
	Entries  []Entry `json:"entries"`
}

// segmentBytes is how much input goes into one segment: the extra space an
// in-place operation needs.
var segmentBytes int64 = 64 << 20

// step lets tests interrupt an operation between its stages.
var step = func(string) {}

func (e Env) archiveBase(path string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return filepath.Join(e.StateDir, "archives", hex.EncodeToString(sum[:12]))
}

func segment(base string, i int) string { return fmt.Sprintf("%s.%04d.tar.zst", base, i) }

// dropArchive removes every file belonging to an archive.
func dropArchive(base string) {
	files, _ := filepath.Glob(base + ".*")
	for _, f := range files {
		if !strings.HasSuffix(f, ".restored") {
			os.Remove(f)
		}
	}
}

func (e Env) manifest(path string) (Manifest, error) {
	m, err := readRecord(e.archiveBase(path) + ".json")
	if err == nil && m.Cache.Path != filepath.Clean(path) {
		err = errors.New("archive record does not match the folder")
	}
	return m, err
}

// Archives lists verified archives.
func (e Env) Archives() []Manifest {
	files, _ := filepath.Glob(filepath.Join(e.StateDir, "archives", "*.json"))
	var out []Manifest
	for _, f := range files {
		var m Manifest
		if readJSON(f, &m) == nil && m.Cache.Path != "" {
			out = append(out, m)
		}
	}
	return out
}

func (m Manifest) item(c Config) Item {
	it := Item{Cache: m.Cache, Mode: c.Modes[m.Cache.Path], Archived: true, Size: m.Packed, Logical: m.Bytes, LastActive: m.Created, Usage: "archived"}
	for _, en := range m.Entries {
		it.count(en)
	}
	return it
}

func (it *Item) count(en Entry) {
	it.Files++
	it.Largest = max(it.Largest, en.Size)
	if en.Type != "h" { // disks hand out whole blocks
		it.Unpacked += (en.Size + 4095) &^ 4095
	}
	if en.Type == "d" {
		it.Unpacked += 4096
	}
}

// summary describes an archive without holding its list of files.
func summary(record string, c Config) (Item, error) {
	var m Manifest
	var sum Item
	if err := eachEntry(record, &m, func(en Entry) { sum.count(en) }); err != nil {
		return sum, err
	}
	if m.Cache.Path == "" {
		return sum, errors.New("the record names no folder")
	}
	it := m.item(c)
	it.Files, it.Largest, it.Unpacked = sum.Files, sum.Largest, sum.Unpacked
	return it, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	progressOf(c.ctx).add(int64(n))
	return n, err
}

// beforeRemove lets tests interfere between verification and removal.
var beforeRemove = func() {}

// segments groups the regular files, by index into entries.
func segments(entries []Entry) [][]int {
	var out [][]int
	var size int64
	for i, en := range entries {
		if en.Type != "f" {
			continue
		}
		if len(out) == 0 || size >= segmentBytes {
			out, size = append(out, nil), 0
		}
		out[len(out)-1] = append(out[len(out)-1], i)
		size += en.Size
	}
	return out
}

func pick(entries []Entry, index []int) []Entry {
	out := make([]Entry, len(index))
	for i, n := range index {
		out[i] = entries[n]
	}
	return out
}

// unchanged reports whether a file is still the one that was inventoried.
func unchanged(path string, en Entry) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == en.Size && info.ModTime().UnixNano() == en.MTime
}

// remove deletes one file, even from a read-only folder. Restoring sets the
// folder's permissions back.
func remove(path string) error {
	err := os.Remove(path)
	if errors.Is(err, fs.ErrPermission) {
		if i, serr := os.Stat(filepath.Dir(path)); serr == nil {
			os.Chmod(filepath.Dir(path), i.Mode().Perm()|0o700)
		}
		os.Chmod(path, 0o600)
		err = os.Remove(path)
	}
	return err
}

// Archive packs a cache into verified segments and removes the folder.
// Normally originals go only after everything is verified. In place, each
// segment's originals go as soon as that segment is verified and on disk, so
// little free space is needed. Either way a failure leaves the folder whole.
func (e Env) Archive(ctx context.Context, c Cache, allowUnproven bool) (Manifest, error) {
	var m Manifest
	if c.Proof == "" && !allowUnproven {
		return m, errors.New("not proven rebuildable; confirm explicitly to archive it")
	}
	if err := safeRoot(e, c.Path); err != nil {
		return m, err
	}
	unlock, err := e.lock()
	if err != nil {
		return m, err
	}
	defer unlock()
	defer e.forget(c.Path)
	c.Path = filepath.Clean(c.Path)
	inPlace := e.InPlaceArchiveFor(c.Path)
	conf, err := e.Load()
	if err != nil {
		return m, err
	}
	base := e.archiveBase(c.Path)
	aside := c.Path + suffixAside
	// A build has replaced what an old archive holds. If it can be rebuilt, the
	// new archive takes its place.
	if exists(base+".json") && c.Proof == "" {
		return m, errors.New("an archive of this folder already exists; restore it first")
	}
	if exists(aside) {
		return m, fmt.Errorf("%s is left over; check it before continuing", aside)
	}
	if _, ok := e.live(c.Path); ok {
		return m, errLive
	}
	if r := BusyReason(c); r != "" {
		return m, errors.New("busy: " + r)
	}
	entries, err := inventory(c.Path)
	if err != nil {
		return m, err
	}
	if why := justWritten(entries); why != "" {
		return m, errors.New("busy: " + why)
	}
	var total, largest int64
	for _, en := range entries {
		total += en.Size
		largest = max(largest, en.Size)
	}
	if err := os.MkdirAll(filepath.Dir(base), 0o700); err != nil {
		return m, err
	}
	// Worst case: incompressible data plus tar headers.
	need := total
	if inPlace {
		need = min(total, segmentBytes+largest)
	}
	need += int64(len(entries))*1024 + margin
	if free, err := freeSpace(filepath.Dir(base)); err != nil {
		return m, err
	} else if free < need {
		return m, fmt.Errorf("not enough free space: need up to %s, have %s", Bytes(need), Bytes(free))
	}
	dropArchive(base) // left by an interrupted attempt that kept its originals
	m = Manifest{Cache: c, Created: time.Now(), Bytes: total, Entries: entries}
	progressOf(ctx).Begin("archiving", 2*total) // each byte is packed, then read back

	// The folder is moved aside so nothing new can open it by path, then
	// checked once more before the first original is removed.
	moved := false
	journal := pending{Op: "archive", Path: c.Path, InPlace: inPlace}
	moveAside := func() error {
		if err := e.journal(journal); err != nil {
			return err
		}
		if err := os.Rename(c.Path, aside); err != nil {
			e.done()
			return fmt.Errorf("cannot move the folder aside (in use?): %w", err)
		}
		moved = true
		renamed := c
		renamed.Path = aside
		if r := BusyReason(renamed); r != "" {
			return errors.New("became busy: " + r)
		}
		return nil
	}
	fail := func(why error) (Manifest, error) {
		if !moved {
			dropArchive(base)
			return m, why
		}
		// recover reads the journal and puts everything back.
		if err := e.recover(); err != nil {
			return m, fmt.Errorf("%v; putting the folder back failed (%v); it will be retried", why, err)
		}
		return m, why
	}
	root := c.Path
	if inPlace {
		if err := moveAside(); err != nil {
			return fail(err)
		}
		root = aside
	}
	for _, index := range segments(entries) {
		files := pick(entries, index)
		seg := segment(base, m.Segments)
		if err := pack(ctx, root, seg, conf.Strength, files); err != nil {
			return fail(fmt.Errorf("packing: %w", err))
		}
		if err := verify(ctx, seg, files); err != nil {
			return fail(fmt.Errorf("verifying: %w", err))
		}
		info, err := os.Stat(seg)
		if err != nil {
			return fail(err)
		}
		m.Packed += info.Size()
		m.Segments++
		for i, n := range index {
			entries[n].SHA256, entries[n].Seg = files[i].SHA256, m.Segments
		}
		if !inPlace {
			continue
		}
		// The record needed to undo this must be on disk before anything goes.
		syncDir(filepath.Dir(base))
		if err := writeRecord(base+".draft", m); err != nil {
			return fail(err)
		}
		step("segment written")
		for _, en := range files {
			path := filepath.Join(aside, filepath.FromSlash(en.Path))
			if !unchanged(path, en) {
				return fail(errors.New("the folder changed while archiving; it was put back"))
			}
			if err := remove(path); err != nil {
				return fail(err)
			}
		}
		step("originals removed")
	}
	if !inPlace {
		beforeRemove()
		if err := moveAside(); err != nil {
			return fail(err)
		}
	}
	now, err := inventory(aside)
	if err != nil {
		return fail(err)
	}
	expected := entries
	if inPlace {
		expected, now = emptied(entries, entries, false), emptied(now, entries, true)
	}
	if !sameTree(expected, now) {
		return fail(errors.New("the folder changed while archiving; it was put back"))
	}
	syncDir(filepath.Dir(base))
	if err := writeRecord(base+".json", m); err != nil {
		return fail(err)
	}
	journal.Commit = true
	if err := e.journal(journal); err != nil {
		return fail(err)
	}
	os.Remove(base + ".draft")
	if err := removeTree(aside); err != nil {
		return m, fmt.Errorf("archived, but removing %s failed: %w", aside, err)
	}
	e.done()
	return m, nil
}

// emptied reduces a listing to what should survive an in-place archive: folders
// and symlinks, plus any regular file that should no longer be there. Later
// names of the hard links in original are expected and ignored. With files
// false, regular files are left out: the expected listing has none.
func emptied(list, original []Entry, files bool) []Entry {
	linked := map[string]bool{}
	for _, en := range original {
		if en.Type == "h" {
			linked[en.Path] = true
		}
	}
	var out []Entry
	for _, en := range list {
		switch {
		case en.Type == "d":
			en.MTime, en.Mode = 0, 0 // removing files changes these
			out = append(out, en)
		case en.Type == "l", files && !linked[en.Path]:
			out = append(out, en)
		}
	}
	return out
}

// pack writes one segment and fills in each file's hash.
func encoderOptions(strength string) []zstd.EOption {
	level, window := zstd.SpeedDefault, 1<<20
	switch strength {
	case "fast":
		level = zstd.SpeedFastest
	case "small":
		level, window = zstd.SpeedBetterCompression, 4<<20
	}
	return []zstd.EOption{zstd.WithEncoderLevel(level), zstd.WithWindowSize(window),
		zstd.WithEncoderConcurrency(1), zstd.WithLowerEncoderMem(true)}
}

func pack(ctx context.Context, root, dest, strength string, files []Entry) error {
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	zw, err := zstd.NewWriter(f, encoderOptions(strength)...)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(zw)
	for i := range files {
		en := &files[i]
		if err := tw.WriteHeader(&tar.Header{Name: en.Path, Size: en.Size, Mode: 0o600, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return err
		}
		src, err := os.Open(filepath.Join(root, filepath.FromSlash(en.Path)))
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(tw, h), ctxReader{ctx, src})
		src.Close()
		if err != nil {
			return err
		}
		en.SHA256 = hex.EncodeToString(h.Sum(nil))
	}
	for _, c := range []io.Closer{tw, zw} {
		if err := c.Close(); err != nil {
			return err
		}
	}
	return f.Sync()
}

// unpack streams one segment, handing each file to sink and checking its hash.
func unpack(ctx context.Context, src string, files []Entry, sink func(Entry) (io.WriteCloser, error)) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true))
	if err != nil {
		return err
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for _, en := range files {
		hd, err := tr.Next()
		if err != nil {
			return fmt.Errorf("%s: %w", en.Path, err)
		}
		if hd.Name != en.Path {
			return fmt.Errorf("unexpected %s in the archive", hd.Name)
		}
		out, err := sink(en)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(out, h), ctxReader{ctx, tr})
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != en.SHA256 {
			return fmt.Errorf("%s does not match its checksum", en.Path)
		}
	}
	if _, err := tr.Next(); err != io.EOF {
		return errors.New("the archive has unexpected extra data")
	}
	// Drain so the zstd frame checksum is checked.
	_, err = io.Copy(io.Discard, zr)
	return err
}

type discard struct{ io.Writer }

func (discard) Close() error { return nil }

func verify(ctx context.Context, path string, files []Entry) error {
	return unpack(ctx, path, files, func(Entry) (io.WriteCloser, error) { return discard{io.Discard}, nil })
}

func segmentFiles(entries []Entry, seg int) []Entry {
	var out []Entry
	for _, en := range entries {
		if en.Type == "f" && en.Seg == seg+1 { // 0 means not packed yet
			out = append(out, en)
		}
	}
	return out
}

// restoredFile does the per-file part of making restored data durable; commit
// does the rest once for the whole segment.
type restoredFile struct{ *os.File }

func (f restoredFile) Close() error {
	return errors.Join(flushFile(f.File), f.File.Close())
}

const modeBits = fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky

func safeEntries(entries []Entry) error {
	for _, en := range entries {
		if !filepath.IsLocal(filepath.FromSlash(en.Path)) || (en.Type == "h" && !filepath.IsLocal(filepath.FromSlash(en.Link))) {
			return fmt.Errorf("unsafe path in archive record: %s", en.Path)
		}
	}
	return nil
}

func makeDirs(root string, entries []Entry) error {
	for _, en := range entries {
		if en.Type != "d" {
			continue
		}
		p := filepath.Join(root, filepath.FromSlash(en.Path))
		if err := os.MkdirAll(p, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(p, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func stamp(path string, en Entry) error {
	t := time.Unix(0, en.MTime)
	if err := os.Chtimes(path, t, t); err != nil {
		return err
	}
	return os.Chmod(path, fs.FileMode(en.Mode)&modeBits)
}

// finishTree adds links, then sets times and permissions. It can be repeated.
func finishTree(root string, entries []Entry, files bool) error {
	at := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	var err error
	for _, en := range entries {
		p := at(en.Path)
		switch en.Type {
		case "h":
			a, aerr := os.Lstat(at(en.Link))
			b, berr := os.Lstat(p)
			if aerr == nil && berr == nil && os.SameFile(a, b) {
				continue
			}
			if berr == nil {
				if err := remove(p); err != nil {
					return err
				}
			}
			err = os.Link(at(en.Link), p)
		case "l":
			// Symlinks come after all data: nothing is written through them.
			if !exists(p) {
				if err = os.Symlink(en.Link, p); err == nil {
					err = setLinkTime(p, en.MTime)
				}
			}
		case "f":
			if files {
				err = stamp(p, en)
			}
		}
		if err != nil {
			return err
		}
	}
	// Folder times and permissions last, deepest first, the root at the end.
	depth := func(en Entry) int {
		if en.Path == "." {
			return -1
		}
		return strings.Count(en.Path, "/")
	}
	dirs := slices.DeleteFunc(slices.Clone(entries), func(en Entry) bool { return en.Type != "d" })
	slices.SortStableFunc(dirs, func(a, b Entry) int { return depth(b) - depth(a) })
	for _, en := range dirs {
		t := time.Unix(0, en.MTime)
		if err := os.Chtimes(at(en.Path), t, t); err != nil {
			return err
		}
		if err := os.Chmod(at(en.Path), fs.FileMode(en.Mode)&modeBits); err != nil {
			return err
		}
	}
	return nil
}

// rollback puts the originals of an unfinished in-place archive back into dir.
// A file still present is never overwritten. Each segment is dropped once its
// files are safely back, so this needs no more space than the archive started with.
func rollback(dir, base string) error {
	m, err := readRecord(base + ".draft")
	if errors.Is(err, fs.ErrNotExist) {
		return nil // nothing had been removed yet
	} else if err != nil {
		return err
	}
	if err := safeEntries(m.Entries); err != nil {
		return err
	}
	if err := makeDirs(dir, m.Entries); err != nil {
		return err
	}
	for i := range m.Segments {
		seg := segment(base, i)
		files := segmentFiles(m.Entries, i)
		missing := slices.ContainsFunc(files, func(en Entry) bool { return !exists(dir, filepath.FromSlash(en.Path)) })
		if !missing {
			os.Remove(seg)
			continue
		}
		var parts []Entry
		err := unpack(context.Background(), seg, files, func(en Entry) (io.WriteCloser, error) {
			dest := filepath.Join(dir, filepath.FromSlash(en.Path))
			if exists(dest) {
				return discard{io.Discard}, nil
			}
			parts = append(parts, en)
			f, err := os.OpenFile(dest+suffixRestore, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			return restoredFile{f}, err
		})
		if err != nil {
			return err
		}
		// Times are set only on files written here; anything already
		// present may be newer and is left exactly as it is.
		for _, en := range parts {
			dest := filepath.Join(dir, filepath.FromSlash(en.Path))
			if err := stamp(dest+suffixRestore, en); err != nil {
				return err
			}
			if err := os.Rename(dest+suffixRestore, dest); err != nil {
				return err
			}
		}
		if err := commit(dir); err != nil {
			return err
		}
		os.Remove(seg)
	}
	if err := finishTree(dir, m.Entries, false); err != nil {
		return err
	}
	return os.Remove(base + ".draft")
}

// Restore rebuilds an archived folder beside its place, then renames it in.
// In place, each segment is deleted once its files are on disk; an interrupted
// restore then continues where it stopped.
// beforeAppear is replaceable in tests.
var beforeAppear = func() {}

// appeared explains a restore that stopped because something, most likely a
// build, created the folder meanwhile. Neither copy is touched.
func appeared(path, tmp string, m Manifest) error {
	where := "the archive is unchanged"
	if m.Consumed > 0 {
		where = "what was unpacked is safe in " + tmp + ", so do not delete that"
	}
	return fmt.Errorf("busy: a new %s appeared while restoring, probably from a build; it was left alone and %s. Remove or rename the new one, then restore again", path, where)
}

// Restore brings back an archive, or turns a compressed folder into a plain one.
func (e Env) Restore(ctx context.Context, path string) error {
	unlock, err := e.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if path, err = filepath.Abs(path); err != nil {
		return err
	}
	defer e.forget(path)
	if s, ok := e.live(path); ok {
		if err := e.stopLive(ctx, s); err != nil {
			return err
		}
		// Otherwise the next scheduled run would compress it again.
		return e.dropMode(path)
	}
	m, err := e.manifest(path)
	if errors.Is(err, fs.ErrNotExist) && exists(path) {
		c, err := e.Lookup(path)
		if err != nil {
			return err
		}
		// Where a mount does the compressing, a plain folder has nothing to undo.
		if UsesMount(path) {
			return fmt.Errorf("%s is not compressed, so there is nothing to restore", path)
		}
		return e.expand(ctx, c)
	}
	if err != nil {
		return fmt.Errorf("no archive for %s: %w", path, err)
	}
	if exists(path) {
		return fmt.Errorf("%s already exists; move it away first (the archive is kept)", path)
	}
	if why := buildingIn(m.Cache); why != "" { // it is about to create the folder itself
		return errors.New("busy: " + why)
	}
	if err := safeEntries(m.Entries); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	base := e.archiveBase(path)
	tmp := path + suffixRestore
	// A restore already under way in place can only be finished that way.
	inPlace := m.Consumed > 0 || e.InPlaceRestoreFor(path)
	largest := m.item(Config{}).Largest
	need := restoreNeed(m.Bytes, m.Packed, largest, len(m.Entries), inPlace)
	if m.Consumed > 0 {
		need = min(need, restoreNeed(segmentBytes+largest, 0, 0, len(m.Entries), false))
	}
	if free, err := freeSpace(filepath.Dir(path)); err != nil {
		return err
	} else if free < need {
		return fmt.Errorf("not enough free space: need %s, have %s", Bytes(need), Bytes(free))
	}
	if m.Consumed == 0 {
		if err := removeTree(tmp); err != nil { // left by an interrupted restore
			return err
		}
	} else if !exists(tmp) {
		return fmt.Errorf("%s, which holds the partly restored files, is missing", tmp)
	}
	ok := false
	defer func() {
		if !ok && m.Consumed == 0 { // no segment deleted yet
			removeTree(tmp)
		}
	}()
	if err := makeDirs(tmp, m.Entries); err != nil {
		return err
	}
	progressOf(ctx).Begin("unpacking", m.Bytes)
	for i := m.Consumed; i < m.Segments; i++ {
		if exists(path) {
			return appeared(path, tmp, m)
		}
		err := unpack(ctx, segment(base, i), segmentFiles(m.Entries, i), func(en Entry) (io.WriteCloser, error) {
			p := filepath.Join(tmp, filepath.FromSlash(en.Path))
			os.Chmod(p, 0o600) // may exist read-only from an interrupted attempt
			// On disk before the archive, or any part of it, is deleted.
			f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			return restoredFile{f}, err
		})
		if err != nil {
			return err
		}
		if !inPlace {
			continue
		}
		// Files and new folder names reach the disk before anything is deleted.
		if err := commit(tmp); err != nil {
			return err
		}
		m.Consumed = i + 1
		if err := writeRecord(base+".json", m); err != nil {
			return err
		}
		step("segment restored")
		os.Remove(segment(base, i))
		step("segment removed")
	}
	// Segments deleted just before an interruption may still be listed.
	if err := finishTree(tmp, m.Entries, true); err != nil {
		return err
	}
	// Everything is on disk before the archive is dropped.
	if err := commit(tmp); err != nil {
		return err
	}
	beforeAppear()
	if exists(path) {
		return appeared(path, tmp, m)
	}
	if err := e.journal(pending{Op: "restore", Path: path, Commit: true}); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		e.done()
		if exists(path) {
			return appeared(path, tmp, m)
		}
		return err
	}
	ok = true
	syncDir(filepath.Dir(path))
	dropArchive(base)
	e.done()
	return nil
}

// Clean deletes a proven-rebuildable cache. The caller must already have the user's confirmation.
func (e Env) Clean(c Cache) error {
	if c.Proof == "" {
		return errors.New("not proven rebuildable; cachezip will not delete it")
	}
	if err := safeRoot(e, c.Path); err != nil {
		return err
	}
	unlock, err := e.lock()
	if err != nil {
		return err
	}
	defer unlock()
	defer e.forget(c.Path)
	if r := BusyReason(c); r != "" {
		return errors.New("busy: " + r)
	}
	if t := newest(c.Path); recent(t) {
		return errors.New("busy: " + writtenNow)
	}
	if s, ok := e.live(c.Path); ok {
		return e.deleteLive(s)
	}
	info, err := os.Lstat(c.Path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("not a real folder")
	}
	aside := filepath.Clean(c.Path) + suffixAside
	if exists(aside) {
		return fmt.Errorf("%s is left over; check it before continuing", aside)
	}
	path := filepath.Clean(c.Path)
	if err := e.journal(pending{Op: "clean", Path: path}); err != nil {
		return err
	}
	if err := os.Rename(c.Path, aside); err != nil {
		e.done()
		return fmt.Errorf("cannot move the folder aside (in use?): %w", err)
	}
	moved := c
	moved.Path = aside
	if r := BusyReason(moved); r != "" {
		if err := os.Rename(aside, c.Path); err != nil {
			return fmt.Errorf("became busy; the folder is safe at %s", aside)
		}
		e.done()
		return errors.New("became busy: " + r)
	}
	if err := e.journal(pending{Op: "clean", Path: path, Commit: true}); err != nil {
		return err
	}
	if err := removeTree(aside); err != nil {
		return err
	}
	e.done()
	return nil
}
