package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// liveFixture needs the three mount tools; they need no root.
func liveFixture(t *testing.T) (Env, Cache) {
	if err := liveReady(); err != nil {
		t.Skip(err)
	}
	env, c := fixture(t)
	old := backendFor
	backendFor = func(string) (backend, error) { return mountBackend{}, nil }
	a := filepath.Join(c.Path, "debug", "app")
	os.Link(a, filepath.Join(c.Path, "debug", "deps", "app-hash"))
	os.Symlink("app", filepath.Join(c.Path, "debug", "link"))
	t.Cleanup(func() {
		backendFor = old
		for _, s := range env.lives() {
			unmount(s.Cache.Path)
			dropLive(env.liveDir(s.Cache.Path))
			removeMountpoint(s.Cache.Path)
		}
	})
	return env, c
}

func contents(t *testing.T, root string) string {
	t.Helper()
	var out []string
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		i, _ := d.Info()
		rel, _ := filepath.Rel(root, p)
		b := []byte{}
		if i.Mode().IsRegular() {
			b, _ = os.ReadFile(p)
			rel += i.ModTime().Format(time.DateTime)
		} else if i.Mode()&os.ModeSymlink != 0 {
			to, _ := os.Readlink(p)
			b = []byte(to)
		}
		out = append(out, rel+i.Mode().String()+string(b))
		return nil
	})
	return strings.Join(out, "\n")
}

// brief keeps the start of every line.
func brief(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		out = append(out, l[:min(len(l), 90)])
	}
	return strings.Join(out, "\n")
}

func TestLiveRoundTrip(t *testing.T) {
	env, c := liveFixture(t)
	want := contents(t, c.Path)
	r, err := env.Compress(ctx, c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.After >= r.Before || !mounted(c.Path) || contents(t, c.Path) != want || exists(c.Path+suffixAside) {
		t.Fatalf("%+v mounted=%v", r, mounted(c.Path))
	}
	if s, _ := env.live(c.Path); !env.liveItem(s).LastActive.Equal(s.Since) {
		t.Fatal("compressing counted as use")
	}
	// Builds write, replace and delete; each pass adds a layer, then they merge.
	for i := range 6 {
		if i > 0 {
			os.Remove(filepath.Join(c.Path, "debug", "new"+string(rune('0'+i-1))))
		}
		write(t, filepath.Join(c.Path, "debug", "new"+string(rune('0'+i))), strings.Repeat("fresh ", 9000), 0o755)
		write(t, filepath.Join(c.Path, "debug", "app"), strings.Repeat("v", i+1), 0o755)
		os.RemoveAll(filepath.Join(c.Path, "again"))
		write(t, filepath.Join(c.Path, "again", string(rune('a'+i))), "x", 0o644)
		want = contents(t, c.Path)
		if r, err := env.Compress(ctx, c, nil); err != nil || r.Files == 0 {
			t.Fatal(i, r, err)
		}
		s, _ := env.live(c.Path)
		if contents(t, c.Path) != want || len(s.Layers) > maxLayers || slices.ContainsFunc(s.Layers, func(l string) bool { return strings.HasSuffix(l, ".d") }) {
			t.Fatalf("pass %d changed the cache %v\nbefore:\n%.1500s\nafter:\n%.1500s", i, s.Layers, brief(want), brief(contents(t, c.Path)))
		}
	}
	items, err := env.Scan(ctx, nil)
	if err != nil || len(items) != 1 || items[0].Live == nil || !items[0].Live.Mounted {
		t.Fatalf("%+v %v", items, err)
	}
	if _, err := env.Archive(ctx, c, false); err == nil {
		t.Fatal("archived a mount")
	}
	os.RemoveAll(filepath.Join(env.StateDir, "archives")) // nothing was ever archived here
	if err := env.Restore(ctx, c.Path); err != nil {
		t.Fatal(err)
	}
	if mounted(c.Path) || contents(t, c.Path) != want || exists(env.liveDir(c.Path)) {
		t.Fatal("not restored to a plain folder")
	}
}

func TestLiveAfterRestart(t *testing.T) {
	env, c := liveFixture(t)
	want := contents(t, c.Path)
	if _, err := env.Compress(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	if err := unmount(c.Path); err != nil {
		t.Fatal(err)
	}
	unmount(filepath.Join(env.liveDir(c.Path), "1.m"))
	// A build now must fail loudly, not fill the folder underneath.
	if err := os.Mkdir(filepath.Join(c.Path, "debug"), 0o755); err == nil {
		t.Fatal("wrote under the mount point")
	}
	if items, _ := env.Scan(ctx, nil); len(items) != 1 || items[0].Live.Mounted {
		t.Fatalf("%+v", items)
	}
	if _, err := env.MountAll(ctx); err != nil || contents(t, c.Path) != want {
		t.Fatal(err)
	}
	if err := env.Clean(c); err != nil || exists(c.Path) || exists(env.liveDir(c.Path)) {
		t.Fatal("not deleted", err)
	}
}

func TestLiveBusy(t *testing.T) {
	env, c := liveFixture(t)
	if _, err := env.Compress(ctx, c, nil); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(c.Path, "new"), "x", 0o644)
	f, _ := os.Open(filepath.Join(c.Path, "new"))
	if _, err := env.Compress(ctx, c, nil); err == nil || !strings.HasPrefix(err.Error(), "busy:") {
		t.Fatal(err)
	}
	if err := env.Restore(ctx, c.Path); err == nil || !strings.Contains(err.Error(), "busy:") {
		t.Fatal(err)
	}
	f.Close()
	if !mounted(c.Path) || !exists(c.Path, "new") {
		t.Fatal("a refused operation disturbed the cache")
	}
}

// A crash at each step must leave the cache complete after the next run.
func TestLiveInterrupted(t *testing.T) {
	for _, at := range []string{"live image checked", "live mounted", "live shelved", "live copied back"} {
		t.Run(at, func(t *testing.T) {
			env, c := liveFixture(t)
			crash := func(f func() error) {
				step = func(s string) {
					if s == at {
						panic("crash")
					}
				}
				defer func() { recover(); step = func(string) {} }()
				f()
			}
			want := contents(t, c.Path)
			compress := func() error { _, err := env.Compress(ctx, c, nil); return err }
			crash(compress)
			if at == "live shelved" || at == "live copied back" {
				write(t, filepath.Join(c.Path, "debug", "more"), "more", 0o644)
				want = contents(t, c.Path)
				if at == "live shelved" {
					crash(compress)
				} else {
					crash(func() error { return env.Restore(ctx, c.Path) })
				}
			}
			unmount(c.Path) // and the machine restarted
			if err := env.Recover(); err != nil {
				t.Fatal(err)
			}
			if _, err := env.MountAll(ctx); err != nil {
				t.Fatal(err)
			}
			if contents(t, c.Path) != want || exists(c.Path+suffixAside) || exists(c.Path+suffixRestore) {
				t.Fatal("contents changed")
			}
			if err := compress(); err != nil || contents(t, c.Path) != want {
				t.Fatal("cannot continue", err)
			}
		})
	}
}
