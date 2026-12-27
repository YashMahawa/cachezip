// Package engine is the engine behind both the CLI and the TUI.
package engine

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Modes a cache can be in. The empty mode means the user has not chosen; it is left alone.
const (
	ModeLeave    = "leave"
	ModeCompress = "compress"
	ModeArchive  = "archive"
)

type Config struct {
	Roots    []string          `json:"roots"`
	Extra    []string          `json:"extra,omitempty"`
	Ignore   []string          `json:"ignore,omitempty"`
	IdleDays int               `json:"idle_days"`
	Modes    map[string]string `json:"modes"`
	// In-place archive and restore need little free space, and are independent.
	// Both are on unless switched off. Archive exists on APFS, Btrfs and NTFS
	// only; restore works everywhere.
	InPlaceArchive bool `json:"in_place_archive"`
	InPlaceRestore bool `json:"in_place_restore"`
	// Behaviour.
	Prefer        string `json:"prefer"`   // what to suggest first: auto, compress, archive
	Strength      string `json:"strength"` // archive compression: fast, balanced, small
	SettleMinutes int    `json:"settle_minutes"`
	EveryMinutes  int    `json:"every_minutes"`
	ReuseMinutes  int    `json:"reuse_minutes"` // how long a scan trusts sizes that look unchanged
	// Appearance of the TUI.
	Accent     string `json:"accent"`
	Sort       string `json:"sort"`
	Layout     string `json:"layout"` // full or compact
	Animations bool   `json:"animations"`
	Onboarded  bool   `json:"onboarded"`
	// Skills installed for AI agents, with the hash of what was written.
	Skills map[string]string `json:"skills,omitempty"`
}

// Env holds the directories the engine works in, so tests can redirect all of them.
type Env struct {
	Home      string
	ConfigDir string
	StateDir  string
	// Per-call overrides of the two in-place settings; nil means use Config.
	InPlaceArchive, InPlaceRestore *bool
}

func DefaultEnv() (Env, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Env{}, err
	}
	conf, err := os.UserConfigDir()
	if err != nil {
		return Env{}, err
	}
	env := Env{Home: home, ConfigDir: filepath.Join(conf, "cachezip"), StateDir: stateDir(home)}
	if d := os.Getenv("CACHEZIP_HOME"); d != "" {
		env = Env{Home: d, ConfigDir: filepath.Join(d, ".cachezip", "config"), StateDir: filepath.Join(d, ".cachezip", "state")}
	}
	return env, nil
}

func (e Env) Load() (Config, error) {
	c := Config{Roots: []string{e.Home}, IdleDays: 14, Modes: map[string]string{}, InPlaceArchive: true, InPlaceRestore: true,
		Prefer: "auto", Strength: "balanced", SettleMinutes: 10, EveryMinutes: 30, ReuseMinutes: 10, Accent: "cyan", Sort: "size", Layout: "full", Animations: true}
	err := readJSON(filepath.Join(e.ConfigDir, "config.json"), &c)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if c.Modes == nil {
		c.Modes = map[string]string{}
	}
	if c.IdleDays < 1 {
		c.IdleDays = 14
	}
	if c.EveryMinutes < 1 {
		c.EveryMinutes = 30
	}
	return c, err
}

func (e Env) Save(c Config) error { return writeJSON(filepath.Join(e.ConfigDir, "config.json"), c) }

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// writeJSON replaces path atomically and durably.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, func(w io.Writer) error { _, err := w.Write(b); return err })
}

// writeFile replaces path in one step, so it is never half written.
func writeFile(path string, fill func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	w := bufio.NewWriter(f)
	if err = fill(w); err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
