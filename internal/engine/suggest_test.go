package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSuggestions(t *testing.T) {
	env, c := fixture(t)
	day := 24 * time.Hour
	age := func(p string, d time.Duration) {
		at := time.Now().Add(-d)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	// Three incremental states of one crate: only the oldest goes.
	inc := filepath.Join(c.Path, "debug", "incremental")
	for i, name := range []string{"app-aaaaaaaaaaaa", "app-bbbbbbbbbbbb", "app-cccccccccccc"} {
		write(t, filepath.Join(inc, name, "s"), "state", 0o644)
		age(filepath.Join(inc, name), time.Duration(i)*day)
	}
	// Two checkouts of one repository: the older one's target is a duplicate.
	copyProj := filepath.Join(env.Home, "code", "app-copy")
	for _, p := range []string{c.Project, copyProj} {
		write(t, filepath.Join(p, ".git", "config"), "[remote \"origin\"]\n\turl = https://example.com/me/app.git\n", 0o644)
	}
	write(t, filepath.Join(copyProj, "Cargo.toml"), "[package]", 0o644)
	write(t, filepath.Join(copyProj, "target", "CACHEDIR.TAG"), "s", 0o644)
	age(filepath.Join(c.Project, ".git", "config"), 0)
	// Installed previews: two newest kept, plus the linked one.
	opt := filepath.Join(env.Home, ".local", "opt")
	for _, v := range []string{"1.0.0", "1.1.0", "1.2.0", "1.10.0"} {
		write(t, filepath.Join(opt, "tool-preview-"+v, "bin"), "x", 0o755)
	}
	os.Symlink(filepath.Join(opt, "tool-preview-1.0.0", "bin"), filepath.Join(opt, "current"))

	got, err := env.Suggest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]Suggestion{}
	for _, s := range got {
		rel, _ := filepath.Rel(env.Home, s.Path)
		found[filepath.ToSlash(rel)] = s
	}
	want := []string{"code/app/target/debug/incremental/app-cccccccccccc", "code/app-copy/target", ".local/opt/tool-preview-1.1.0"}
	if os.PathSeparator == '\\' { // no symlinks: the pinned build is not pinned
		want = want[:2]
	}
	for _, w := range want {
		if _, ok := found[w]; !ok {
			t.Errorf("missing %s in %v", w, found)
		}
	}
	for _, keep := range []string{".local/opt/tool-preview-1.0.0", ".local/opt/tool-preview-1.10.0", "code/app/target", "code/app/target/debug/incremental/app-aaaaaaaaaaaa"} {
		if _, ok := found[keep]; ok && os.PathSeparator == '/' {
			t.Errorf("must keep %s", keep)
		}
	}
	// Removal needs a current id and the folder to be idle.
	if _, err := env.RemoveSuggestion(ctx, "nope"); err == nil {
		t.Fatal("removed something unknown")
	}
	old := found[want[0]]
	if _, err := env.RemoveSuggestion(ctx, old.ID); err != nil || exists(old.Path) || !exists(c.Path, "debug", "app") {
		t.Fatal(err)
	}
}

func TestSettings(t *testing.T) {
	env, c := fixture(t)
	all, err := env.Settings()
	if err != nil || len(all) < 12 {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.Label == "" || s.Help == "" || s.Group == "" {
			t.Error("incomplete setting", s.Key)
		}
	}
	for key, value := range map[string]string{"idle-days": "45", "accent": "green", "in-place-restore": "off", "strength": "small", "layout": "compact"} {
		if err := env.Set(key, "", value); err != nil {
			t.Fatal(key, err)
		}
	}
	got, _ := env.Load()
	if got.IdleDays != 45 || got.Accent != "green" || got.InPlaceRestore || got.Strength != "small" {
		t.Fatalf("%+v", got)
	}
	for _, bad := range [][3]string{{"accent", "", "plaid"}, {"idle-days", "", "0"}, {"nope", "", "1"}, {"folders", "add", c.Path + "-missing"}, {"folders", "", c.Project}} {
		if env.Set(bad[0], bad[1], bad[2]) == nil {
			t.Error("accepted", bad)
		}
	}
	if err := env.Set("ignore", "add", c.Project); err != nil {
		t.Fatal(err)
	}
	if err := env.Set("ignore", "remove", c.Project); err != nil {
		t.Fatal(err)
	}
	// Archives stay restorable at every strength.
	want := describe(t, c.Path)
	for _, s := range []string{"fast", "balanced", "small"} {
		env.Set("strength", "", s)
		if _, err := env.Archive(ctx, c, false); err != nil {
			t.Fatal(s, err)
		}
		if err := env.Restore(ctx, c.Path); err != nil {
			t.Fatal(s, err)
		}
	}
	same(t, c, want)
}
