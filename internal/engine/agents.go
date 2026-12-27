package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/YashMahawa/cachezip/skill"
)

// Agent is an AI agent that can be taught to use cachezip with a skill file.
type Agent struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	Skill     string `json:"skill"` // where its copy goes
	Found     bool   `json:"found"` // the agent is on this computer
	Installed bool   `json:"installed"`
	// Edited copies are never replaced or removed: somebody changed them.
	Edited bool `json:"edited,omitempty"`
}

// Agents lists the agents a skill can be installed for.
func (e Env) Agents() []Agent {
	c, _ := e.Load()
	known := []struct {
		key, name, variable, folder string
		signs                       []string // folders that show the agent is here, besides its own
	}{
		{"claude-code", "Claude Code", "CLAUDE_CONFIG_DIR", ".claude", nil},
		{"codex", "Codex", "CODEX_HOME", ".codex", nil},
		{"cursor", "Cursor", "", ".cursor", nil},
		{"gemini", "Gemini CLI", "", ".gemini", nil},
		{"copilot", "GitHub Copilot", "", ".copilot", nil},
		{"opencode", "OpenCode", "", ".config/opencode", nil},
		{"antigravity", "Antigravity", "", ".gemini/config", []string{".gemini/antigravity", ".antigravity"}},
		{"others", "Amp, Cline, Goose and others", "", ".agents", nil},
	}
	var out []Agent
	for _, k := range known {
		dir := filepath.Join(e.Home, filepath.FromSlash(k.folder))
		// An agent's own variable counts only for the real home, not a test's.
		if v := os.Getenv(k.variable); k.variable != "" && filepath.IsAbs(v) && isUserHome(e.Home) {
			dir = v
		}
		a := Agent{Key: k.key, Name: k.name, Skill: filepath.Join(dir, "skills", "cachezip", "SKILL.md")}
		for _, p := range append(k.signs, "") {
			p = filepath.Join(e.Home, filepath.FromSlash(p))
			if len(k.signs) == 0 {
				p = dir
			}
			if p != e.Home && isDir(p) {
				a.Found = true
			}
		}
		if have, err := os.ReadFile(a.Skill); err == nil {
			a.Installed = true
			// A copy behind a link belongs to whoever made the link.
			linked := false
			for _, p := range []string{a.Skill, filepath.Dir(a.Skill)} {
				if i, err := os.Lstat(p); err != nil || i.Mode()&os.ModeSymlink != 0 {
					linked = true
				}
			}
			a.Edited = linked || !bytes.Equal(have, skill.Text) && c.Skills[k.key] != digest(have)
		}
		out = append(out, a)
	}
	return out
}

func isUserHome(dir string) bool {
	home, err := os.UserHomeDir()
	return err == nil && home == dir
}

func isDir(p string) bool {
	i, err := os.Stat(p)
	return err == nil && i.IsDir()
}

func digest(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Teach installs the skill for an agent, or removes it. The key "all" means
// every agent found here when adding, and every copy of ours when removing.
func (e Env) Teach(key string, on bool) error {
	var errs []error
	known := key == "all"
	for _, a := range e.Agents() {
		if key == "all" && (on && !a.Found || !on && (!a.Installed || a.Edited)) || key != "all" && a.Key != key {
			continue
		}
		known = true
		if err := e.teach(a, on); err != nil {
			errs = append(errs, err)
		}
	}
	if !known {
		var keys []string
		for _, a := range e.Agents() {
			keys = append(keys, a.Key)
		}
		return fmt.Errorf("unknown agent %q; choose from: all, %s", key, strings.Join(keys, ", "))
	}
	return errors.Join(errs...)
}

func (e Env) teach(a Agent, on bool) error {
	if a.Edited {
		return fmt.Errorf("%s was changed by hand, so it is left as it is", a.Skill)
	}
	if !on && !a.Installed {
		return nil
	}
	c, err := e.Load()
	if err != nil {
		return err
	}
	if !on {
		if err := os.Remove(a.Skill); err != nil {
			return err
		}
		os.Remove(filepath.Dir(a.Skill)) // only if nothing else is in it
		delete(c.Skills, a.Key)
		return e.Save(c)
	}
	if err := os.MkdirAll(filepath.Dir(a.Skill), 0o755); err != nil {
		return err
	}
	if err := writeFile(a.Skill, func(w io.Writer) error { _, err := w.Write(skill.Text); return err }); err != nil {
		return err
	}
	if c.Skills == nil {
		c.Skills = map[string]string{}
	}
	c.Skills[a.Key] = digest(skill.Text)
	return e.Save(c)
}

// RefreshSkills brings copies installed by an older version up to date.
func (e Env) RefreshSkills() {
	c, _ := e.Load()
	for _, a := range e.Agents() {
		if old := c.Skills[a.Key]; a.Installed && !a.Edited && old != "" && old != digest(skill.Text) {
			e.teach(a, true)
		}
	}
}

func (e Env) taught() []string {
	var out []string
	for _, a := range e.Agents() {
		if a.Installed {
			out = append(out, a.Key)
		}
	}
	slices.Sort(out)
	return out
}
