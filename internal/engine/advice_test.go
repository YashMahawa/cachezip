package engine

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSuggestedAction(t *testing.T) {
	env, c := fixture(t)
	native := false
	if method, _ := CanCompress(c.Path); method != "" && !UsesMount(c.Path) {
		native = true
	}
	old := Item{Cache: c, Saving: 1 << 30, Usage: "old"}
	busy := old
	busy.Usage = "active"
	unproven, small, archived := old, old, old
	unproven.Proof, small.Saving, archived.Archived = "", 0, true
	pick := func(disk, other string) string {
		if native {
			return disk
		}
		return other
	}
	for _, x := range []struct {
		it   Item
		want string
	}{{old, pick("compress", "archive")}, {busy, pick("compress", "idle")}, {unproven, pick("compress", "leave")}, {small, "leave"}, {archived, "restore"}} {
		if got := env.Suggested(x.it); got != x.want {
			t.Errorf("%+v: %s, want %s", x.it, got, x.want)
		}
	}
	if err := env.Set("prefer", "", "archive"); err != nil {
		t.Fatal(err)
	}
	if got := env.Suggested(old); got != "archive" {
		t.Error("the preference is ignored:", got)
	}
	if a := strings.Join(env.Advice(unproven, "archive"), " "); !strings.Contains(a, "gone until you restore") || !strings.Contains(a, "not proven") {
		t.Error(a)
	}
	if a := strings.Join(env.Advice(old, "idle"), " "); !strings.Contains(a, "it is off") {
		t.Error(a)
	}
	it, err := env.Inspect(ctx, c.Path)
	if err != nil || it.Size == 0 || it.Usage == "" {
		t.Fatalf("%+v %v", it, err)
	}
}

func TestRemoveSeveral(t *testing.T) {
	env, _ := fixture(t)
	for i, v := range []string{"1.0.0", "1.1.0", "1.2.0", "1.3.0"} {
		p := filepath.Join(env.Home, ".local", "opt", "tool-preview-"+v)
		write(t, filepath.Join(p, "bin"), "x", 0o755)
		at := time.Now().Add(time.Duration(i-9) * time.Hour)
		os.Chtimes(p, at, at)
	}
	all, err := env.Suggest(ctx)
	if err != nil || len(all) != 2 {
		t.Fatal(all, err)
	}
	freed, err := env.RemoveSuggestions(ctx, []string{all[0].ID, "gone", all[1].ID}, nil)
	if err == nil || freed == 0 || exists(all[0].Path) || exists(all[1].Path) {
		t.Fatal("one unknown item must not stop the others, and must be reported:", freed, err)
	}
}

// The scheduler belongs to the whole account: another home must not reach it.
func TestScheduleOfAnotherHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no files to write")
	}
	bin := t.TempDir()
	for _, n := range []string{"systemctl", "launchctl"} {
		write(t, filepath.Join(bin, n), "#!/bin/sh\necho x >> "+bin+"/called\n", 0o755)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	env, _ := fixture(t)
	for _, on := range []bool{true, false} {
		if err := SetSchedule(env, "/x/cachezip", on); err != nil || env.ScheduleInstalled() != on {
			t.Fatal(on, err)
		}
	}
	if exists(bin, "called") {
		t.Fatal("reached the real scheduler")
	}
	t.Setenv("HOME", env.Home)
	if err := SetSchedule(env, "/x/cachezip", true); err != nil || !exists(bin, "called") {
		t.Fatal("does not work in the real home", err)
	}
}
