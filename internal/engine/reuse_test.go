package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sizeIn(t *testing.T, items []Item, err error, path string) int64 {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Path == path {
			return it.Size
		}
	}
	t.Fatal("not found", path, items)
	return 0
}

func TestReuse(t *testing.T) {
	env, c := fixture(t)
	scan := func() int64 { items, err := env.Scan(ctx, nil); return sizeIn(t, items, err, c.Path) }
	rescan := func() int64 { items, err := env.Rescan(ctx, nil); return sizeIn(t, items, err, c.Path) }
	first := scan()
	// Something too deep to notice: kept until asked, or until the time is up.
	deep := filepath.Join(c.Path, "debug", "a", "b", "c")
	write(t, filepath.Join(deep, "x"), "x", 0o644)
	first = scan()
	write(t, filepath.Join(deep, "big"), strings.Repeat("x", 1<<20), 0o644)
	if scan() != first {
		t.Fatal("measured an unchanged cache again")
	}
	if rescan() <= first {
		t.Fatal("a full scan must measure")
	}
	write(t, filepath.Join(deep, "big2"), strings.Repeat("x", 1<<20), 0o644)
	before := scan()
	all := env.loadMeasured()
	m := all[c.Path]
	m.At = m.At.Add(-11 * time.Minute)
	all[c.Path] = m
	writeJSON(env.measuredFile(), all)
	if scan() <= before {
		t.Fatal("trusted for longer than the setting")
	}
	// A build writes near the top: seen at once.
	before = scan()
	write(t, filepath.Join(c.Path, "debug", "new-binary"), strings.Repeat("y", 1<<20), 0o755)
	if scan() <= before {
		t.Fatal("missed a build")
	}
	// A new project is found at once.
	write(t, filepath.Join(env.Home, "code", "two", "package.json"), "{}", 0o644)
	write(t, filepath.Join(env.Home, "code", "two", "node_modules", "x", "i.js"), "x", 0o644)
	items, err := env.Scan(ctx, nil)
	sizeIn(t, items, err, filepath.Join(env.Home, "code", "two", "node_modules"))
	// An edited source counts as use although the cache is untouched.
	past := time.Now().AddDate(0, 0, -90)
	filepath.WalkDir(c.Project, func(p string, _ fs.DirEntry, _ error) error { return os.Chtimes(p, past, past) })
	usage := func() string {
		items, _ := env.Scan(ctx, nil)
		for _, it := range items {
			if it.Path == c.Path {
				return it.Usage
			}
		}
		return ""
	}
	if u := usage(); u != "old" {
		t.Fatal(u)
	}
	write(t, filepath.Join(c.Project, "src", "main.rs"), "fn main(){}", 0o644)
	os.Chtimes(filepath.Join(c.Project, "src", "main.rs"), time.Now(), time.Now())
	if u := usage(); u == "old" {
		t.Fatal("missed an edit")
	}
	// Our own changes are never hidden, not even by a scan that began earlier.
	scan()
	stale := env.loadMeasured()
	env.forget(filepath.Join(c.Path, "debug", "deps"))
	env.saveMeasured(stale)
	if !env.loadMeasured()[c.Path].Cleared {
		t.Fatal("an older scan overwrote a change")
	}
	if err := env.Set("reuse-minutes", "", "0"); err != nil {
		t.Fatal(err)
	}
	before = scan()
	write(t, filepath.Join(deep, "big3"), strings.Repeat("x", 1<<20), 0o644)
	if scan() <= before {
		t.Fatal("0 must always measure")
	}
}

func TestAgentWorktrees(t *testing.T) {
	env, c := fixture(t)
	write(t, filepath.Join(c.Project, ".git", "config"), "[remote \"origin\"]\n\turl = https://example.com/me/app.git\n", 0o644)
	make := func(dir string, age time.Duration) string {
		write(t, filepath.Join(dir, ".git"), "gitdir: "+filepath.Join(c.Project, ".git", "worktrees", "w")+"\n", 0o644)
		write(t, filepath.Join(dir, "Cargo.toml"), "[package]", 0o644)
		write(t, filepath.Join(dir, "target", "CACHEDIR.TAG"), "s", 0o644)
		at := time.Now().Add(-age)
		filepath.WalkDir(dir, func(p string, _ fs.DirEntry, _ error) error { return os.Chtimes(p, at, at) })
		return filepath.Join(dir, "target")
	}
	busy := make(filepath.Join(c.Project, ".claude", "worktrees", "task"), time.Hour)
	quiet := make(filepath.Join(env.Home, ".codex", "worktrees", "old"), 5*24*time.Hour)
	sibling := make(filepath.Join(c.Project, ".worktrees", "x"), time.Hour)
	private := make(filepath.Join(env.Home, ".codex", "other"), time.Hour)
	hidden := make(filepath.Join(env.Home, ".secret", "p"), time.Hour)
	conf, _ := env.Load()
	found := map[string]bool{}
	for _, x := range Detect(env, conf) {
		found[x.Path] = true
	}
	for _, p := range []string{busy, quiet, sibling} {
		if !found[p] {
			t.Error("missed", p)
		}
	}
	if found[private] || found[hidden] {
		t.Error("entered other hidden folders")
	}
	write(t, filepath.Join(c.Project, "src", "now.rs"), "x", 0o644)
	os.Chtimes(filepath.Join(c.Project, "src", "now.rs"), time.Now(), time.Now())
	list, err := env.Suggest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dup := map[string]bool{}
	for _, s := range list {
		dup[s.Path] = s.Kind == "duplicate-cache"
	}
	if !dup[quiet] || dup[busy] || dup[sibling] || dup[c.Path] {
		t.Fatal("only the quiet worktree is a leftover:", dup)
	}
}
