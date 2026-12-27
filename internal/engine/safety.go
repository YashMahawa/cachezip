package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

var errLocked = errors.New("another cachezip operation is running")

// lock serialises every operation that changes files.
func (e Env) lock() (func(), error) {
	if err := os.MkdirAll(e.StateDir, 0o700); err != nil {
		return nil, err
	}
	unlock, err := lockFile(filepath.Join(e.StateDir, "lock"))
	if err != nil {
		return nil, err
	}
	if err := e.recover(); err != nil {
		unlock()
		return nil, fmt.Errorf("finishing an interrupted operation: %w", err)
	}
	return unlock, nil
}

// pending records the one destructive step in flight. Commit means every check
// passed and the step must be finished; otherwise it must be undone.
type pending struct {
	Op      string `json:"op"` // archive, clean, restore
	Path    string `json:"path"`
	Commit  bool   `json:"commit"`
	InPlace bool   `json:"in_place,omitempty"`
}

func (e Env) pendingFile() string { return filepath.Join(e.StateDir, "pending.json") }

func (e Env) journal(p pending) error { return writeJSON(e.pendingFile(), p) }

func (e Env) done() { os.Remove(e.pendingFile()) }

// Recover finishes or undoes an interrupted operation, if there is one.
func (e Env) Recover() error {
	if !exists(e.pendingFile()) {
		return nil
	}
	unlock, err := e.lock()
	if errors.Is(err, errLocked) {
		return nil // it is not interrupted, just running
	}
	if err == nil {
		unlock()
	}
	return err
}

// recover is called with the lock held.
func (e Env) recover() error {
	var p pending
	if err := readJSON(e.pendingFile(), &p); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	base := e.archiveBase(p.Path)
	switch aside := p.Path + suffixAside; {
	case p.Op == "live" || p.Op == "unlive":
		if err := e.recoverLive(p); err != nil {
			return err
		}
	case p.Op == "restore":
		tmp := p.Path + suffixRestore
		if p.Commit && !exists(tmp) && exists(p.Path) {
			dropArchive(base)
		} else if m, err := e.manifest(p.Path); err == nil && m.Consumed == 0 {
			if err := removeTree(tmp); err != nil {
				return err
			}
		}
	case p.Commit:
		if err := removeTree(aside); err != nil {
			return err
		}
		os.Remove(base + ".draft")
	default:
		if p.InPlace && exists(aside) {
			// Put the data back even if a build has since recreated the folder.
			if err := rollback(aside, base); err != nil {
				return err
			}
		}
		if exists(aside) && !exists(p.Path) {
			if err := os.Rename(aside, p.Path); err != nil {
				return err
			}
		}
		if p.Op == "archive" && (p.InPlace || exists(p.Path)) {
			dropArchive(base)
		}
	}
	return os.Remove(e.pendingFile())
}

// safeRoot refuses folders too broad to ever be a cache.
func safeRoot(e Env, path string) error {
	p := resolve(filepath.Clean(path))
	if !filepath.IsAbs(p) || p == filepath.Dir(p) || within(resolve(e.Home), p) || within(resolve(e.StateDir), p) || within(p, resolve(e.StateDir)) {
		return fmt.Errorf("%s is too broad or holds cachezip's own data", path)
	}
	for _, name := range []string{".git", "Documents", "Desktop", "Downloads", "Pictures", ".ssh", ".config"} {
		if p == filepath.Join(resolve(e.Home), name) || filepath.Base(p) == ".git" {
			return fmt.Errorf("%s holds personal or repository data", path)
		}
	}
	return nil
}

// Entry is one object in a cache tree.
type Entry struct {
	Path   string `json:"p"` // slash separated, relative to the cache
	Type   string `json:"t"` // d, f, l (symlink), h (hard link)
	Size   int64  `json:"s,omitempty"`
	Mode   uint32 `json:"m"`
	MTime  int64  `json:"mt"`
	Link   string `json:"l,omitempty"`
	SHA256 string `json:"h,omitempty"`
	Seg    int    `json:"g,omitempty"`
}

// inventory lists a tree and refuses anything that could not be removed and recreated faithfully.
func inventory(root string) ([]Entry, error) { return inventoryOf(root, true) }

// inventoryOf can skip the check for links from outside, which an overlay cannot answer.
func inventoryOf(root string, links bool) ([]Entry, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a real folder", root)
	}
	dev := statFile(root, info).id.dev
	var out []Entry
	first := map[fileID]string{}
	want := map[fileID]uint64{}
	got := map[fileID]uint64{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err // unreadable means unknown, and unknown is left alone
		}
		info, err := infoOf(path, d)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		st := statFile(path, info)
		if !ownedByMe(st) {
			return fmt.Errorf("%s belongs to another user", path)
		}
		e := Entry{Path: filepath.ToSlash(rel), Mode: uint32(info.Mode()), MTime: info.ModTime().UnixNano()}
		switch {
		case info.IsDir():
			if st.id.dev != dev {
				return fmt.Errorf("%s is a mount point", path)
			}
			if d.Name() == ".git" && exists(path, "HEAD") && !within(path, filepath.Join(root, "git")) && filepath.Base(root) != "git" {
				return fmt.Errorf("%s is a git repository that may hold unpushed work", filepath.Dir(path))
			}
			e.Type = "d"
		case info.Mode()&fs.ModeSymlink != 0:
			e.Type = "l"
			if e.Link, err = os.Readlink(path); err != nil {
				return err
			}
		case info.Mode().IsRegular():
			e.Type, e.Size = "f", info.Size()
			if st.nlink > 1 {
				got[st.id]++
				want[st.id] = st.nlink
				if to, ok := first[st.id]; ok {
					e.Type, e.Link, e.Size = "h", to, 0
				} else {
					first[st.id] = e.Path
				}
			}
		default:
			return fmt.Errorf("%s is a special file", path)
		}
		out = append(out, e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for id, n := range want {
		if links && got[id] < n {
			return nil, fmt.Errorf("%s is hard-linked outside the folder (a shared package store?); compress it instead", first[id])
		}
	}
	return out, nil
}

func sameTree(a, b []Entry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		x.SHA256, y.SHA256 = "", ""
		x.Seg, y.Seg = 0, 0
		// The root's time changes when it is renamed aside on some filesystems.
		if x.Path == "." {
			x.MTime, y.MTime = 0, 0
		}
		if x != y {
			return false
		}
	}
	return true
}

// removeTree deletes a tree, first making read-only folders (Go module cache) writable.
func removeTree(root string) error {
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			if i, e := d.Info(); e == nil && i.Mode().Perm()&0o700 != 0o700 {
				os.Chmod(path, i.Mode().Perm()|0o700)
			}
		}
		return nil
	})
	return os.RemoveAll(root)
}
