package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUnpackForecast(t *testing.T) {
	env, c := fixture(t)
	want := describe(t, c.Path)
	before, err := env.Inspect(ctx, c.Path)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := env.Compressed(ctx); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	if _, err := env.Archive(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time from the kept summary
		list, err := env.Compressed(ctx)
		if err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
		u := list[0]
		if !u.Fits || u.How != "archive" || u.Unpacked < before.Size || u.Unpacked > before.Size+200<<10 || u.Needs < u.Unpacked || u.FreeAfter != u.Free+u.Now-u.Unpacked {
			t.Fatalf("%+v, was %d", u, before.Size)
		}
	}
	u := Unpack{Now: 10 << 30, Unpacked: 40 << 30, Needs: 41 << 30}
	small, tight := u, u
	small.judge(20<<30, true)
	tight.judge(42<<30-10<<30+10<<30, false)
	if small.Fits || !strings.Contains(small.Why, "21.0 GB more") || !tight.Fits || !tight.Tight {
		t.Fatalf("%+v %+v", small, tight)
	}
	one := Unpack{Now: 1, Unpacked: 6, Needs: 7, Free: 10, FreeAfter: 5, Fits: true}
	if fit, after := FitAll([]Unpack{one, one}); fit != 1 || after != 5 {
		t.Fatal(fit, after)
	}
	if err := env.Restore(ctx, c.Path); err != nil {
		t.Fatal(err)
	}
	same(t, c, want)
	if list, _ := env.Compressed(ctx); len(list) != 0 {
		t.Fatal("still listed", list)
	}
	if err := env.Restore(ctx, c.Path); err == nil {
		t.Fatal("nothing to decompress")
	}
}

// Writers that the process list does not show, as in a container.
func TestUnseenWriter(t *testing.T) {
	env, c := fixture(t)
	past := time.Now().Add(-time.Hour)
	filepath.WalkDir(c.Path, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, past, past) })
	quietFor = time.Minute
	defer func() { quietFor = 0 }()
	os.WriteFile(filepath.Join(c.Path, "debug", "fresh.o"), []byte("x"), 0o644)
	if _, err := env.Archive(ctx, c, false); err == nil || !strings.HasPrefix(err.Error(), "busy: ") {
		t.Fatal("archived while being written", err)
	}
	if err := env.Clean(c); err == nil || !exists(c.Path, "debug", "fresh.o") {
		t.Fatal("deleted while being written", err)
	}
	filepath.WalkDir(c.Path, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, past, past) })
	if _, err := env.Archive(ctx, c, false); err != nil {
		t.Fatal(err)
	}
}

func TestBuildDuringRestore(t *testing.T) {
	for _, inPlace := range []bool{false, true} {
		env, c, want := many(t)
		if _, err := env.Archive(ctx, c, false); err != nil {
			t.Fatal(err)
		}
		// A build already running in the project.
		processes = func() ([]Proc, error) { return []Proc{{PID: 1 << 30, Cmd: "cargo build", Cwd: c.Project}}, nil }
		if err := env.Restore(ctx, c.Path); err == nil || !strings.HasPrefix(err.Error(), "busy: ") || exists(c.Path) {
			t.Fatal("restored under a build", err)
		}
		// An agent that is about to build must be able to restore.
		processes = func() ([]Proc, error) { return []Proc{{PID: 1 << 30, Cmd: "claude", Cwd: c.Project}}, nil }
		env.InPlaceRestore = &inPlace
		// One that starts half way and makes a folder of its own.
		n := 0
		step = func(s string) {
			if s == "segment removed" || s == "restored tree" {
				if n++; n == 1 {
					write(t, filepath.Join(c.Path, "new"), "from the build", 0o644)
				}
			}
		}
		if !inPlace {
			beforeAppear = func() { step("restored tree") }
		}
		err := env.Restore(ctx, c.Path)
		beforeAppear = func() {}
		step = func(string) {}
		if err == nil || !strings.HasPrefix(err.Error(), "busy: ") || !exists(c.Path, "new") {
			t.Fatal(inPlace, "clash not noticed:", err)
		}
		if err := os.RemoveAll(c.Path); err != nil {
			t.Fatal(err)
		}
		if err := env.Restore(ctx, c.Path); err != nil {
			t.Fatal(inPlace, "cannot continue:", err)
		}
		same(t, c, want)
	}
}

func TestMoreBuildTools(t *testing.T) {
	c := Cache{Path: "/p/app/target", Project: "/p/app"}
	for cmd, busy := range map[string]bool{
		"/usr/bin/cc1plus -quiet x.cc": true, "clang++ -c x.cc": true, "java -cp /g org.gradle.launcher.GradleMain build": true,
		"node /x/node_modules/.bin/vite build": true, "python -m pip install torch": true, "dotnet build": true, "/usr/bin/ld -o x": true,
		"java -cp /g org.gradle.launcher.daemon.bootstrap.GradleDaemon 8.5": false, "node /x/.bin/vite": false, "python train.py": false, "firefox": false,
	} {
		if got := busyIn(c, []Proc{{PID: 2, Cmd: cmd, Cwd: ""}}, 1) != ""; got != busy {
			t.Errorf("%s: busy=%v", cmd, got)
		}
	}
}

// A build makes the folder again in the instant it was moved aside.
func TestRecreatedWhileAway(t *testing.T) {
	env, c := fixture(t)
	aside := c.Path + suffixAside
	for _, op := range []pending{{Op: "live", Path: c.Path}, {Op: "archive", Path: c.Path}} {
		if err := env.journal(op); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(c.Path, aside); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(c.Path, "CACHEDIR.TAG"), "new", 0o644)
		if err := env.Recover(); err != nil || exists(env.pendingFile()) {
			t.Fatal(op.Op, "stuck:", err)
		}
		if !exists(aside, "debug", "app") || !exists(c.Path, "CACHEDIR.TAG") {
			t.Fatal(op.Op, "lost a copy")
		}
		list, err := env.Suggest(ctx)
		if err != nil || len(list) != 1 || list[0].Kind != "leftover" || list[0].Path != aside {
			t.Fatalf("%s: %+v %v", op.Op, list, err)
		}
		os.RemoveAll(c.Path)
		os.Rename(aside, c.Path)
	}
}

func TestArchiveOfRebuiltFolder(t *testing.T) {
	env, c := fixture(t)
	want := describe(t, c.Path)
	if _, err := env.Archive(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(c.Path, "debug", "app"), "rebuilt", 0o755)
	list, err := env.Suggest(ctx)
	if err != nil || len(list) != 1 || list[0].Kind != "old-archive" {
		t.Fatalf("%+v %v", list, err)
	}
	// Without the folder it is the only copy: never deleted this way.
	os.Rename(c.Path, c.Path+"-x")
	if err := env.removeFound(ctx, list[0]); err == nil {
		t.Fatal("deleted the only copy")
	}
	if err := env.Restore(ctx, c.Path); err != nil {
		t.Fatal(err)
	}
	same(t, c, want)
	if _, err := env.Archive(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	os.Rename(c.Path+"-x", c.Path)
	unproven := c
	unproven.Proof = ""
	if _, err := env.Archive(ctx, unproven, true); err == nil {
		t.Fatal("replaced an archive that cannot be rebuilt")
	}
	rebuilt := describe(t, c.Path)
	if _, err := env.Archive(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	if err := env.Restore(ctx, c.Path); err != nil {
		t.Fatal(err)
	}
	same(t, c, rebuilt)
}

// CacheZip's own changes must not count as something writing to the folder.
func TestDecompressRightAway(t *testing.T) {
	env, c := fixture(t)
	if _, err := CanCompress(c.Path); err != nil {
		t.Skip(err)
	}
	filepath.WalkDir(c.Path, func(p string, _ os.DirEntry, _ error) error {
		old := time.Now().Add(-time.Hour)
		return os.Chtimes(p, old, old)
	})
	quietFor = time.Minute
	defer func() { quietFor = 0 }()
	t.Cleanup(func() {
		for _, s := range env.lives() {
			unmount(s.Cache.Path)
		}
	})
	if _, err := env.Compress(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	if platform, _ := backendFor(c.Path); platform != nil {
		if _, ok := platform.(expander); !ok {
			if _, ok := platform.(mountBackend); !ok {
				t.Skip("cannot be turned back here")
			}
		}
	}
	if err := env.Restore(ctx, c.Path); err != nil {
		t.Fatal(err)
	}
}
