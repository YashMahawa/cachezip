package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// many is a fixture with several segments, a hard link and a read-only folder.
func many(t *testing.T) (Env, Cache, []string) {
	env, c := fixture(t)
	inPlaceCapable = func(string) bool { return true }
	segmentBytes = 1000
	for _, n := range []string{"a", "b", "c"} {
		write(t, filepath.Join(c.Path, "obj", n), strings.Repeat(n, 9000), 0o644)
	}
	write(t, filepath.Join(c.Path, "ro", "locked"), strings.Repeat("r", 9000), 0o400)
	if err := os.Link(filepath.Join(c.Path, "obj", "a"), filepath.Join(c.Path, "z-link")); err != nil {
		t.Fatal(err)
	}
	os.Chmod(filepath.Join(c.Path, "ro"), 0o555)
	t.Cleanup(func() { os.Chmod(filepath.Join(c.Path, "ro"), 0o755) })
	return env, c, describe(t, c.Path)
}

func same(t *testing.T, c Cache, want []string) {
	t.Helper()
	if got := describe(t, c.Path); !slices.Equal(want, got) {
		t.Fatalf("folder differs:\n%s\n---\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
	}
}

// crash runs f and stops it, as a killed process would, at the nth time stage is reached.
func crash(stage string, n int, f func()) (crashed bool) {
	step = func(s string) {
		if s == stage {
			if n--; n == 0 {
				panic("killed")
			}
		}
	}
	defer func() {
		step = func(string) {}
		crashed = recover() != nil
	}()
	f()
	return
}

func TestInPlaceRoundTrip(t *testing.T) {
	unix_(t)
	env, c, want := many(t)
	removedEarly := false
	step = func(s string) {
		if s == "originals removed" && !exists(c.Path+suffixAside, "CACHEDIR.TAG") {
			removedEarly = true
		}
	}
	m, err := env.Archive(ctx, c, false)
	if err != nil {
		t.Fatal(err)
	}
	if m.Segments < 4 || !removedEarly || exists(c.Path) || exists(c.Path+suffixAside) {
		t.Fatalf("segments %d, freed as it went %v", m.Segments, removedEarly)
	}
	gone := false
	step = func(s string) {
		if s == "segment removed" && !exists(segment(env.archiveBase(c.Path), 0)) {
			gone = true
		}
	}
	if err := env.Restore(ctx, c.Path); err != nil {
		t.Fatal(err)
	}
	if !gone {
		t.Fatal("archive did not shrink while restoring")
	}
	same(t, c, want)
}

func TestInPlaceArchiveInterrupted(t *testing.T) {
	unix_(t)
	for _, stage := range []string{"segment written", "originals removed"} {
		for n := 1; n <= 4; n++ {
			env, c, want := many(t)
			if !crash(stage, n, func() { env.Archive(ctx, c, false) }) {
				t.Fatal("did not reach", stage, n)
			}
			if err := env.Recover(); err != nil {
				t.Fatal(stage, n, err)
			}
			same(t, c, want)
			if left, _ := filepath.Glob(env.archiveBase(c.Path) + ".*"); len(left) != 0 || exists(c.Path+suffixAside) {
				t.Fatal(stage, n, "left over", left)
			}
		}
	}
}

func TestInPlaceArchiveStopsSafely(t *testing.T) {
	unix_(t)
	// Cancelled halfway.
	env, c, want := many(t)
	cancelled, cancel := context.WithCancel(ctx)
	step = func(s string) {
		if s == "originals removed" {
			cancel()
		}
	}
	if _, err := env.Archive(cancelled, c, false); err == nil {
		t.Fatal("cancel ignored")
	}
	same(t, c, want)
	// A build writes into the folder after its files started going.
	env, c, _ = many(t)
	step = func(s string) {
		if s == "originals removed" {
			write(t, filepath.Join(c.Path+suffixAside, "obj", "new"), "fresh", 0o644)
		}
	}
	if _, err := env.Archive(ctx, c, false); err == nil {
		t.Fatal("change ignored")
	}
	if !exists(c.Path, "obj", "new") || !exists(c.Path, "obj", "a") || !exists(c.Path, "debug", "app") || len(env.Archives()) != 0 {
		t.Fatal("new and old files must both survive")
	}
	// A file not yet packed is rewritten: the new content and time must stay.
	env, c, _ = many(t)
	var at time.Time
	step = func(s string) {
		p := filepath.Join(c.Path+suffixAside, "obj", "c")
		if s == "originals removed" && at.IsZero() {
			os.WriteFile(p, []byte("rebuilt"), 0o644)
			i, _ := os.Stat(p)
			at = i.ModTime()
		}
	}
	if _, err := env.Archive(ctx, c, false); err == nil {
		t.Fatal("rewrite ignored")
	}
	p := filepath.Join(c.Path, "obj", "c")
	b, _ := os.ReadFile(p)
	if i, err := os.Stat(p); err != nil || string(b) != "rebuilt" || !i.ModTime().Equal(at) {
		t.Fatalf("rewritten file altered: %q %v", b, err)
	}
	// Killed, then a build recreates the folder before recovery runs.
	env, c, _ = many(t)
	kept := filepath.Join(c.Path+suffixAside, "ro")
	t.Cleanup(func() { os.Chmod(kept, 0o755) })
	crash("originals removed", 2, func() { env.Archive(ctx, c, false) })
	write(t, filepath.Join(c.Path, "rebuilt"), "x", 0o644)
	if err := env.Recover(); err != nil {
		t.Fatal(err)
	}
	if !exists(c.Path, "rebuilt") || !exists(c.Path+suffixAside, "debug", "app") || !exists(c.Path+suffixAside, "obj", "a") {
		t.Fatal("originals must be kept aside, the rebuild untouched")
	}
}

func TestInPlaceRestoreResumes(t *testing.T) {
	unix_(t)
	for _, stage := range []string{"segment restored", "segment removed"} {
		for n := 1; n <= 4; n++ {
			env, c, want := many(t)
			if _, err := env.Archive(ctx, c, false); err != nil {
				t.Fatal(err)
			}
			if !crash(stage, n, func() { env.Restore(ctx, c.Path) }) {
				t.Fatal("did not reach", stage, n)
			}
			// Turning the setting off must not discard what was already unpacked.
			off := false
			env.InPlaceRestore = &off
			if err := env.Restore(ctx, c.Path); err != nil {
				t.Fatal(stage, n, err)
			}
			same(t, c, want)
		}
	}
}

func TestInPlaceSwitches(t *testing.T) {
	env, c, _ := many(t)
	if !env.InPlaceArchiveFor(c.Path) || !env.InPlaceRestoreFor(c.Path) {
		t.Fatal("both are on by default")
	}
	conf, _ := env.Load()
	conf.InPlaceArchive = false
	env.Save(conf)
	if env.InPlaceArchiveFor(c.Path) || !env.InPlaceRestoreFor(c.Path) {
		t.Fatal("the switches are independent")
	}
	// ext4: no in-place archive; restore is on unless switched off.
	inPlaceCapable = func(string) bool { return false }
	conf.InPlaceArchive = true
	env.Save(conf)
	if env.InPlaceArchiveFor(c.Path) || !env.InPlaceRestoreFor(c.Path) {
		t.Fatal("only restore is in place here")
	}
	conf.InPlaceRestore = false
	env.Save(conf)
	if env.InPlaceRestoreFor(c.Path) {
		t.Fatal("restore can be switched off")
	}
}

// Plain files only, so this also runs on Windows.
func TestInPlacePlainFiles(t *testing.T) {
	env, c := fixture(t)
	inPlaceCapable = func(string) bool { return true }
	segmentBytes = 1000
	want := describe(t, c.Path)
	if _, err := env.Archive(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	if err := env.Restore(ctx, c.Path); err != nil {
		t.Fatal(err)
	}
	same(t, c, want)
}

// The ext4 case: whole-folder archive, then a shrinking restore, by relative path.
func TestExt4InPlaceRestore(t *testing.T) {
	env, c := fixture(t)
	segmentBytes = 1000
	want := describe(t, c.Path)
	if _, err := env.Archive(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	shrank := false // on by default
	step = func(s string) { shrank = shrank || s == "segment removed" }
	t.Chdir(c.Project)
	if err := env.RestoreAndMark(ctx, "target"); err != nil {
		t.Fatal(err)
	}
	if !shrank {
		t.Fatal("not restored in place")
	}
	same(t, c, want)
	if left, _ := filepath.Glob(env.archiveBase(c.Path) + ".*.zst"); len(left) != 0 {
		t.Fatal("archive not deleted:", left)
	}
}
