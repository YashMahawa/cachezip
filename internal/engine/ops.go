package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Lookup finds a known cache by path, live or archived. Unknown folders are refused.
func (e Env) Lookup(path string) (Cache, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Cache{}, err
	}
	if m, err := e.manifest(abs); err == nil {
		return m.Cache, nil
	}
	if s, ok := e.live(abs); ok {
		return s.Cache, nil
	}
	c, err := e.Load()
	if err != nil {
		return Cache{}, err
	}
	// Re-run the rules on this folder now rather than trusting an old scan.
	candidates := append(projectCaches(filepath.Dir(abs)), globalCaches(e.Home)...)
	for _, x := range c.Extra {
		if p, err := filepath.Abs(x); err == nil && realDir(p) {
			candidates = append(candidates, custom(p))
		}
	}
	for _, f := range candidates {
		if f.Path == abs && !ignored(c, abs) {
			return f, nil
		}
	}
	return Cache{}, fmt.Errorf("%s is not a cache cachezip recognises", abs)
}

var errLive = errors.New("it is kept compressed; restore it to a normal folder first")

// SetMode records the user's choice. It changes no cache files.
func (e Env) SetMode(path, mode string) error {
	c, err := e.Lookup(path)
	if err != nil {
		return err
	}
	switch mode {
	case ModeCompress:
		if !exists(c.Path) {
			return errors.New("restore it first")
		}
		if _, err := CanCompress(c.Path); err != nil {
			return err
		}
	case ModeArchive:
		if _, ok := e.live(c.Path); ok {
			return errLive
		}
	case ModeLeave:
	default:
		return fmt.Errorf("unknown mode %q (compress, archive, leave)", mode)
	}
	conf, err := e.Load()
	if err != nil {
		return err
	}
	conf.Modes[c.Path] = mode
	return e.Save(conf)
}

// Action is one thing the scheduled pass did or declined to do.
type Action struct {
	Path   string `json:"path"`
	Action string `json:"action"`
	Detail string `json:"detail"`
}

// Auto applies the chosen modes: compress new files, archive what has been idle.
// Unproven caches are never archived here.
func (e Env) Auto(ctx context.Context) ([]Action, error) {
	c, err := e.Load()
	if err != nil {
		return nil, err
	}
	var out []Action
	if _, err := e.MountAll(ctx); err != nil {
		out = append(out, Action{"", "skip", err.Error()})
	}
	paths := make([]string, 0, len(c.Modes))
	for p := range c.Modes {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, path := range paths {
		mode := c.Modes[path]
		if mode == ModeLeave || !exists(path) {
			continue
		}
		cache, err := e.Lookup(path)
		if err != nil {
			out = append(out, Action{path, "skip", err.Error()})
			continue
		}
		switch mode {
		case ModeCompress:
			if s, ok := e.live(path); ok {
				it := e.liveItem(s)
				if it.Live.New < packWorth || time.Since(it.LastActive) < time.Duration(c.SettleMinutes)*time.Minute {
					continue
				}
			}
			r, err := e.Compress(ctx, cache, nil)
			if err != nil {
				out = append(out, Action{path, "skip", err.Error()})
			} else if r.Files > 0 {
				out = append(out, Action{path, "compressed", fmt.Sprintf("%d files, %s freed", r.Files, Bytes(r.Before-r.After))})
			}
		case ModeArchive:
			it, err := Measure(ctx, cache)
			if err != nil {
				return out, err
			}
			last := it.LastActive
			if cache.Project != "" {
				if t := newestSource(cache.Project); t.After(last) {
					last = t
				}
			}
			// A restore counts as use, or old timestamps would re-archive it at once.
			if info, err := os.Stat(e.restoredMark(path)); err == nil && info.ModTime().After(last) {
				last = info.ModTime()
			}
			if time.Since(last) < time.Duration(c.IdleDays)*24*time.Hour {
				continue
			}
			m, err := e.Archive(ctx, cache, false)
			if err != nil {
				out = append(out, Action{path, "skip", err.Error()})
			} else {
				out = append(out, Action{path, "archived", fmt.Sprintf("%s into %s", Bytes(m.Bytes), Bytes(m.Packed))})
			}
		}
	}
	return out, ctx.Err()
}

func (e Env) restoredMark(path string) string { return e.archiveBase(path) + ".restored" }

// Needed lists archived caches that a command run in dir would use.
func (e Env) Needed(dir string, command []string, cargoTarget string) []string {
	tool := ""
	if len(command) > 0 {
		tool = strings.TrimSuffix(strings.ToLower(filepath.Base(command[0])), ".exe")
	}
	shared := map[string][]string{
		"cargo":  {"cargo-registry", "cargo-git"},
		"gradle": {"gradle-cache"}, "gradlew": {"gradle-cache"},
		"npm": {"npm-cache"}, "go": {"go-mod", "go-build"}, "xcodebuild": {"derived-data"},
	}[tool]
	// Only a project folder pulls in the projects below it; home or / must not.
	isProject := firstExisting(dir, "Cargo.toml", "package.json", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts") != ""
	var out []string
	conf, _ := e.Load()
	for _, it := range e.archivedItems(conf) {
		c := it.Cache
		switch {
		case c.Project != "" && (within(dir, c.Project) || isProject && within(c.Project, dir)):
		case slices.Contains(shared, c.Kind):
		case tool == "cargo" && cargoTarget != "" && c.Path == filepath.Clean(cargoTarget):
		// Shared target folders cannot be tied to a project, so bring them all back.
		case tool == "cargo" && c.Kind == "cargo-target" && c.Project == "":
		default:
			continue
		}
		out = append(out, c.Path)
	}
	return out
}

// RestoreAndMark restores and remembers when, so idle archiving waits again.
func (e Env) RestoreAndMark(ctx context.Context, path string) error {
	for waited := false; ; waited = true {
		err := e.Restore(ctx, path)
		if err == nil {
			break
		}
		if !errors.Is(err, errLocked) {
			return err
		}
		if !waited {
			fmt.Fprintln(os.Stderr, "cachezip: waiting for another operation to finish")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	mark := e.restoredMark(abs)
	if err := os.MkdirAll(filepath.Dir(mark), 0o700); err != nil {
		return err
	}
	return os.WriteFile(mark, nil, 0o600)
}

// Bytes formats a size for people.
func Bytes(n int64) string {
	const units = "KMGT"
	if n < 1024 && n > -1024 {
		return fmt.Sprintf("%d B", n)
	}
	v, i := float64(n)/1024, 0
	for (v >= 1024 || v <= -1024) && i < len(units)-1 {
		v /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %cB", v, units[i])
}
