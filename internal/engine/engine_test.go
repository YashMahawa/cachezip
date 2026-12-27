package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

// fixture is a throwaway home with one cargo project; no real process is consulted.
func fixture(t *testing.T) (Env, Cache) {
	t.Helper()
	processes = func() ([]Proc, error) { return nil, nil }
	quietFor = 0
	beforeRemove = func() {}
	settle = 0
	segmentBytes = 64 << 20
	step = func(string) {}
	// Never consult a real docker.
	dockerCommand = func(ctx context.Context, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "cachezip-test-no-docker")
	}
	inPlaceCapable = func(string) bool { return false }
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	env := Env{Home: home, ConfigDir: filepath.Join(home, ".cfg"), StateDir: filepath.Join(home, ".state")}
	proj := filepath.Join(home, "code", "app")
	write(t, filepath.Join(proj, "Cargo.toml"), "[package]", 0o644)
	write(t, filepath.Join(proj, "target", "CACHEDIR.TAG"), "Signature", 0o644)
	write(t, filepath.Join(proj, "target", "debug", "deps", "lib.rlib"), strings.Repeat("compressible ", 20000), 0o644)
	write(t, filepath.Join(proj, "target", "debug", "app"), strings.Repeat("binary", 5000), 0o755)
	return env, Cache{Path: filepath.Join(proj, "target"), Project: proj, Kind: "cargo-target", Proof: "test"}
}

func write(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1_600_000_000, 123_456_789)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

// describe captures everything archive mode promises to preserve.
func describe(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		info, _ := infoOf(p, d)
		rel, _ := filepath.Rel(root, p)
		s := fmt.Sprintf("%s %v", rel, info.Mode())
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			to, _ := os.Readlink(p)
			s += " -> " + to
		case info.Mode().IsRegular():
			b, _ := os.ReadFile(p)
			st := statFile(p, info)
			s += fmt.Sprintf(" %x %d links=%d", sha256.Sum256(b), info.ModTime().UnixNano(), st.nlink)
		default:
			s += fmt.Sprintf(" %d", info.ModTime().UnixNano())
		}
		out = append(out, s)
		return nil
	})
	return out
}

func unix_(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symlinks and Unix permissions")
	}
}

func TestArchiveRestoreRoundTrip(t *testing.T) {
	unix_(t)
	env, c := fixture(t)
	p := func(s ...string) string { return filepath.Join(append([]string{c.Path}, s...)...) }
	if err := os.Link(p("debug", "app"), p("debug", "app-hard")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("debug/app", p("latest")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nowhere/at/all", p("dangling")); err != nil {
		t.Fatal(err)
	}
	write(t, p("ro", "locked"), "read only", 0o400)
	if err := os.Chmod(p("ro"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(p("ro"), 0o755) })
	before := describe(t, c.Path)

	m, err := env.Archive(ctx, c, false)
	if err != nil {
		t.Fatal(err)
	}
	if exists(c.Path) || exists(c.Path+suffixAside) || m.Packed >= m.Bytes {
		t.Fatalf("originals not removed or nothing saved: %+v", m.Packed)
	}
	if err := env.Restore(ctx, c.Path); err != nil {
		t.Fatal(err)
	}
	if after := describe(t, c.Path); !slices.Equal(before, after) {
		t.Fatalf("restore differs:\n%s\n---\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
	}
	if len(env.Archives()) != 0 {
		t.Fatal("archive record left behind")
	}
}

func TestArchiveRefusals(t *testing.T) {
	unix_(t)
	cases := map[string]func(t *testing.T, env Env, c *Cache){
		"unproven": func(_ *testing.T, _ Env, c *Cache) { c.Proof = "" },
		"busy": func(_ *testing.T, _ Env, c *Cache) {
			processes = func() ([]Proc, error) { return []Proc{{PID: 1, Cmd: "/usr/bin/cargo build"}}, nil }
		},
		"unreadable process list": func(_ *testing.T, _ Env, c *Cache) {
			processes = func() ([]Proc, error) { return nil, errors.New("no") }
		},
		"linked outside": func(t *testing.T, env Env, c *Cache) {
			if err := os.Link(filepath.Join(c.Path, "debug", "app"), filepath.Join(env.Home, "keep")); err != nil {
				t.Fatal(err)
			}
		},
		"nested repository": func(t *testing.T, _ Env, c *Cache) {
			write(t, filepath.Join(c.Path, "vendor", ".git", "HEAD"), "ref", 0o644)
		},
		"changed during archive": func(t *testing.T, _ Env, c *Cache) {
			path := c.Path
			beforeRemove = func() { write(t, filepath.Join(path, "debug", "new"), "fresh output", 0o644) }
		},
		"home itself": func(_ *testing.T, env Env, c *Cache) { c.Path = env.Home },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			env, c := fixture(t)
			original := c.Path
			setup(t, env, &c)
			if _, err := env.Archive(ctx, c, false); err == nil {
				t.Fatal("expected a refusal")
			}
			if !exists(original, "debug", "app") || len(env.Archives()) != 0 || exists(original+suffixAside) {
				t.Fatal("refusal must leave the folder exactly in place")
			}
			left, _ := filepath.Glob(filepath.Join(env.StateDir, "archives", "*"))
			if len(left) != 0 {
				t.Fatalf("partial files left: %v", left)
			}
		})
	}
}

func TestCorruptArchiveKeepsEverything(t *testing.T) {
	env, c := fixture(t)
	if _, err := env.Archive(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	file := segment(env.archiveBase(c.Path), 0)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/2] ^= 0xff
	os.WriteFile(file, b, 0o600)
	if err := env.Restore(ctx, c.Path); err == nil {
		t.Fatal("corrupt archive restored")
	}
	if exists(c.Path) || exists(c.Path+suffixRestore) || !exists(file) {
		t.Fatal("must leave no half folder and keep the archive")
	}
}

func TestInterrupted(t *testing.T) {
	// Killed after moving aside but before the checks finished: put it back.
	env, c := fixture(t)
	os.MkdirAll(env.StateDir, 0o700)
	env.journal(pending{Op: "archive", Path: c.Path})
	os.Rename(c.Path, c.Path+suffixAside)
	unlock, err := env.lock()
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if !exists(c.Path, "debug", "app") || exists(env.pendingFile()) {
		t.Fatal("not put back")
	}
	// Killed while deleting after commit: finish the job, keep the archive.
	if _, err := env.Archive(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(c.Path+suffixAside, "half"), "x", 0o644)
	env.journal(pending{Op: "archive", Path: c.Path, Commit: true})
	if err := env.Restore(ctx, c.Path); err != nil {
		t.Fatal(err)
	}
	if exists(c.Path+suffixAside) || !exists(c.Path, "debug", "app") {
		t.Fatal("interrupted removal not finished")
	}
	// Cancelling leaves the folder alone.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := env.Archive(cancelled, c, false); err == nil || !exists(c.Path, "debug", "app") {
		t.Fatal("cancel must not remove anything")
	}
}

func TestClean(t *testing.T) {
	env, c := fixture(t)
	unproven := c
	unproven.Proof = ""
	if env.Clean(unproven) == nil || !exists(c.Path) {
		t.Fatal("deleted an unproven folder")
	}
	if err := env.Clean(c); err != nil || exists(c.Path) {
		t.Fatal(err)
	}
}

func TestDetectAndScan(t *testing.T) {
	env, c := fixture(t)
	code := filepath.Join(env.Home, "code")
	write(t, filepath.Join(code, "web", "package.json"), "{}", 0o644)
	write(t, filepath.Join(code, "web", "node_modules", "x", "package.json"), "{}", 0o644)
	write(t, filepath.Join(code, "notes", "target", "diary.txt"), "not a cache", 0o644)
	write(t, filepath.Join(env.Home, ".cargo", "registry", "crate"), "src", 0o644)

	past := time.Now().Add(-90 * 24 * time.Hour)
	filepath.WalkDir(c.Project, func(p string, _ fs.DirEntry, _ error) error { return os.Chtimes(p, past, past) })
	items, err := env.Scan(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Item{}
	for _, it := range items {
		got[it.Path] = it
	}
	if len(items) != 3 {
		t.Fatalf("want target, node_modules, registry; got %v", items)
	}
	if got[filepath.Join(code, "web", "node_modules")].Proof != "" {
		t.Fatal("node_modules without a lockfile is not proven")
	}
	target := got[c.Path]
	if target.Saving <= target.Size/2 || target.Usage != "old" {
		t.Fatalf("estimate %d of %d, usage %s", target.Saving, target.Size, target.Usage)
	}
	if _, err := env.Lookup(filepath.Join(code, "notes", "target")); err == nil {
		t.Fatal("unknown folder accepted")
	}
}

func TestBusyRules(t *testing.T) {
	c := Cache{Path: "/p/app/target", Project: "/p/app"}
	cases := []struct {
		p    Proc
		busy bool
	}{
		{Proc{Cmd: "rustc --crate-name x"}, true},
		{Proc{Cmd: "node /usr/lib/node_modules/npm/bin/npm-cli.js ci"}, true},
		{Proc{Cmd: "go test ./..."}, true},
		{Proc{Cmd: "java -cp x org.gradle.wrapper.GradleWrapperMain build"}, true},
		{Proc{Cmd: "vim", Paths: []string{"/p/app/target/debug/log"}}, true},
		{Proc{Cmd: "/p/app/target/debug/app"}, true},
		{Proc{Cmd: "node server.js", Cwd: "/p/app"}, true},
		{Proc{Cmd: "-zsh", Cwd: "/p/app"}, false},
		{Proc{Cmd: "npm run dev", Cwd: "/elsewhere"}, false},
		{Proc{Cmd: "cachezip run -- cargo build", Cwd: "/p/app"}, false},
		{Proc{Cmd: "vim /p/app/target-old/x", Cwd: "/p/other"}, false},
	}
	for _, tc := range cases {
		tc.p.PID = 2
		if got := busyIn(c, []Proc{tc.p}, 1) != ""; got != tc.busy {
			t.Errorf("%+v: busy=%v", tc.p, got)
		}
	}
}

func TestRealProcessListSeesOpenFile(t *testing.T) {
	env, c := fixture(t)
	_ = env
	f, err := os.Open(filepath.Join(c.Path, "debug", "app"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	procs, err := listProcesses()
	if err != nil && runtime.GOOS == "windows" {
		t.Skip("no PowerShell here: ", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// Ignore whatever else the machine is building; look only at this process.
	procs = slices.DeleteFunc(procs, func(p Proc) bool { return p.PID != os.Getpid() })
	if why := busyIn(c, procs, -1); !strings.Contains(why, "files open") {
		t.Fatalf("open file not seen: %q", why)
	}
}

type fake struct{ got []string }

func (*fake) Name() string  { return "fake" }
func (*fake) Since() bool   { return true }
func (*fake) InPlace() bool { return false }
func (f *fake) Compress(_ context.Context, files []string) (int, error) {
	f.got = append(f.got, files...)
	return 0, nil
}

func TestCompressSelection(t *testing.T) {
	env, c := fixture(t)
	f := &fake{}
	old := backendFor
	backendFor = func(string) (backend, error) { return f, nil }
	defer func() { backendFor = old }()
	os.Link(filepath.Join(c.Path, "debug", "app"), filepath.Join(c.Path, "debug", "app-hard"))
	r, err := env.Compress(ctx, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Files != 1 || r.Skipped != 2 {
		t.Fatalf("%+v %v", r, f.got)
	}
	time.Sleep(20 * time.Millisecond)
	f.got = nil
	if _, err := env.Compress(ctx, c, nil); err != nil || len(f.got) != 0 {
		t.Fatalf("second run redid files: %v %v", f.got, err)
	}
}

func TestAutoAndRestoreOnDemand(t *testing.T) {
	env, c := fixture(t)
	write(t, filepath.Join(c.Project, "src", "main.rs"), "fn main(){}", 0o644)
	// Age every folder too: the newest write is what counts.
	old := time.Now().Add(-90 * 24 * time.Hour)
	filepath.WalkDir(c.Project, func(p string, _ fs.DirEntry, _ error) error { return os.Chtimes(p, old, old) })
	if err := env.SetMode(c.Path, ModeArchive); err != nil {
		t.Fatal(err)
	}
	a, err := env.Auto(ctx)
	if err != nil || len(a) != 1 || a[0].Action != "archived" {
		t.Fatalf("%v %v", a, err)
	}
	if got := env.Needed(env.Home, []string{"cargo"}, ""); len(got) != 0 {
		t.Fatalf("home must not pull in every project: %v", got)
	}
	need := env.Needed(filepath.Join(c.Project, "src"), []string{"cargo", "build"}, "")
	if len(need) != 1 {
		t.Fatal(need)
	}
	if err := env.RestoreAndMark(ctx, need[0]); err != nil {
		t.Fatal(err)
	}
	if a, _ := env.Auto(ctx); len(a) != 0 {
		t.Fatalf("re-archived right after use: %v", a)
	}
}

func TestSchedule(t *testing.T) {
	env := Env{Home: "/h"}
	for _, os := range []string{"linux", "darwin", "windows"} {
		files, enable, disable := Schedule(env, os, "/a dir/cachezip")
		all := fmt.Sprint(files, enable, disable)
		if !strings.Contains(all, "/a dir/cachezip") || !strings.Contains(all, "auto") {
			t.Errorf("%s: %s", os, all)
		}
	}
}

func TestRestorePlainFolderSaysSo(t *testing.T) {
	unix_(t)
	env, c := fixture(t)
	if !UsesMount(c.Path) {
		t.Skip("this disk compresses in place")
	}
	before := describe(t, c.Path)
	err := env.Restore(ctx, c.Path)
	if err == nil || !strings.Contains(err.Error(), "nothing to restore") {
		t.Fatalf("got %v", err)
	}
	if !slices.Equal(before, describe(t, c.Path)) {
		t.Fatal("the folder changed")
	}
}
