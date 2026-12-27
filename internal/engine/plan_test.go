package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlan(t *testing.T) {
	env, c := fixture(t)
	if err := env.Set("prefer", "", "archive"); err != nil {
		t.Fatal(err)
	}
	old := Item{Cache: c, Size: 10 << 20, Saving: 8 << 20, Usage: "old"}
	fresh, unproven, left := old, old, old
	fresh.Path, fresh.Usage = c.Path+"2", "active"
	unproven.Path, unproven.Proof = c.Path+"3", ""
	left.Path, left.Mode = c.Path+"4", ModeLeave
	now, later := env.Plan([]Item{old, fresh, unproven, left})
	if len(now) != 1 || now[0].Action != "archive" || now[0].Path != c.Path || len(later) != 1 || later[0].Path != fresh.Path {
		t.Fatalf("%+v %+v", now, later)
	}
	if freed, err := env.Do(ctx, now[0]); err != nil || freed <= 0 || exists(c.Path) {
		t.Fatal(freed, err)
	}
}

// A damaged or shortened record must be an error, never a smaller archive.
func TestRecord(t *testing.T) {
	env, c := fixture(t)
	if _, err := env.Archive(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	file := env.archiveBase(c.Path) + ".json"
	m, err := readRecord(file)
	if err != nil || len(m.Entries) == 0 || m.Segments == 0 {
		t.Fatalf("%+v %v", m, err)
	}
	// The older, indented form reads the same.
	if err := writeJSON(file, m); err != nil {
		t.Fatal(err)
	}
	again, err := readRecord(file)
	if err != nil || len(again.Entries) != len(m.Entries) || again.Entries[1] != m.Entries[1] || again.Bytes != m.Bytes {
		t.Fatalf("%+v %v", again, err)
	}
	whole, _ := os.ReadFile(file)
	for _, n := range []int{0, 1, len(whole) / 2, len(whole) - 2} {
		os.WriteFile(file, whole[:n], 0o600)
		if _, err := readRecord(file); err == nil {
			t.Fatal("accepted a record cut at", n)
		}
	}
	os.WriteFile(file, whole, 0o600)
	if err := env.Restore(ctx, c.Path); err != nil {
		t.Fatal(err)
	}
}

func TestOwnLauncher(t *testing.T) {
	for cmd, want := range map[string]bool{
		"npm exec cachezip": true, "npm exec cachezip@latest free": true, "node /home/u/.npm/_npx/1/node_modules/.bin/cachezip": true,
		"node /usr/lib/node_modules/npm/bin/npx-cli.js cachezip": true,
		"npm install cachezip": false, "node server.js": false, "cargo build": false, "vim cachezip": false,
	} {
		if got := ownLauncher(strings.Fields(cmd)); got != want {
			t.Error(cmd, got)
		}
	}
}

func TestLastingCopy(t *testing.T) {
	env, _ := fixture(t)
	exe := filepath.Join(env.Home, ".npm", "_npx", "ab", "cachezip")
	write(t, exe, "program", 0o755)
	got, err := env.lasting(exe)
	if err != nil || strings.Contains(got, "_npx") {
		t.Fatal(got, err)
	}
	if b, _ := os.ReadFile(got); string(b) != "program" {
		t.Fatal("not copied")
	}
	if same, _ := env.lasting("/usr/local/bin/cachezip"); same != "/usr/local/bin/cachezip" {
		t.Fatal(same)
	}
}

func TestShellsOnlyMention(t *testing.T) {
	c := Cache{Path: "/p/target", Project: "/p"}
	shell := []Proc{{PID: 1, Cmd: "/bin/bash -c cachezip list; npm install", Cwd: "/p"}}
	if why := busyIn(c, shell, 0); why != "" {
		t.Fatal(why)
	}
	if why := buildIn(c, shell, 0); why != "" {
		t.Fatal(why)
	}
	if busyIn(c, append(shell, Proc{PID: 2, Cmd: "npm install", Cwd: "/p/web"}), 0) == "" {
		t.Fatal("missed the real one")
	}
}

func TestBuildElsewhere(t *testing.T) {
	c := Cache{Path: "/w/p/target", Project: "/w/p"}
	for _, x := range []struct {
		proc  Proc
		cache Cache
		busy  bool
	}{
		{Proc{Cmd: "cargo build", Cwd: "/w/q"}, c, false},
		{Proc{Cmd: "cargo build", Cwd: "/w/p/sub"}, c, true},
		{Proc{Cmd: "make all", Cwd: "/w"}, c, true}, // a build of everything
		{Proc{Cmd: "cargo build --manifest-path /w/p/Cargo.toml", Cwd: "/w/q"}, c, true},
		{Proc{Cmd: "cargo build"}, c, true}, // cannot tell where
		{Proc{Cmd: "cargo build", Cwd: "/w/q", Paths: []string{"/w/p/target/debug/.cargo-lock"}}, c, true},
		{Proc{Cmd: "cargo build", Cwd: "/w/q"}, Cache{Path: "/h/.cargo/registry"}, true}, // shared
	} {
		x.proc.PID = 5
		if why := busyIn(x.cache, []Proc{x.proc}, 1); (why != "") != x.busy {
			t.Errorf("%+v: %q", x.proc, why)
		}
	}
}
