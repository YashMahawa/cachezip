package engine

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/YashMahawa/cachezip/skill"
)

func TestTeachAgents(t *testing.T) {
	home := t.TempDir()
	e := Env{Home: home, ConfigDir: filepath.Join(home, "conf"), StateDir: filepath.Join(home, "state")}
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	os.MkdirAll(filepath.Join(home, ".cursor", "skills", "cachezip"), 0o755)
	mine := filepath.Join(home, ".cursor", "skills", "cachezip", "SKILL.md")
	os.WriteFile(mine, []byte("my own"), 0o644)
	claude := filepath.Join(home, ".claude", "skills", "cachezip", "SKILL.md")

	if err := e.Set("agents", "add", "all"); err == nil {
		t.Error("a hand-made skill must be reported")
	}
	if got, _ := os.ReadFile(claude); string(got) != string(skill.Text) {
		t.Fatal("not installed")
	}
	if i, _ := os.Stat(claude); i.Mode().Perm()&0o400 == 0 {
		t.Fatal("not readable")
	}
	if got, _ := os.ReadFile(mine); string(got) != "my own" {
		t.Fatal("replaced somebody's own skill")
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); err == nil {
		t.Fatal("made a folder for an agent that is not here")
	}

	// A copy from an older version is refreshed; an edited one is not.
	os.WriteFile(claude, []byte("older"), 0o644)
	c, _ := e.Load()
	c.Skills["claude-code"] = digest([]byte("older"))
	e.Save(c)
	e.RefreshSkills()
	if got, _ := os.ReadFile(claude); string(got) != string(skill.Text) {
		t.Fatal("not refreshed")
	}
	os.WriteFile(claude, []byte("edited"), 0o644)
	e.RefreshSkills()
	if got, _ := os.ReadFile(claude); string(got) != "edited" {
		t.Fatal("overwrote an edit")
	}
	if e.Teach("claude-code", false) == nil {
		t.Fatal("removed an edit")
	}

	// An agent named on purpose is set up even if it is not here yet.
	if err := e.Teach("codex", true); err != nil || !slices.Contains(e.taught(), "codex") {
		t.Fatal(err, e.taught())
	}
	if err := e.Set("agents", "remove", "codex"); err != nil || slices.Contains(e.taught(), "codex") {
		t.Fatal(err, e.taught())
	}
	if e.Teach("nobody", true) == nil {
		t.Fatal("unknown agent")
	}
}
