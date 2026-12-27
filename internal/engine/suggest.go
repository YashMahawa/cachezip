package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Suggestion is something that could be removed, and why. Nothing is removed
// until the user confirms that one item.
type Suggestion struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Path  string `json:"path"`
	Size  int64  `json:"size_bytes"`
	Why   string `json:"why"`
	Risk  string `json:"risk"` // "rebuilds" or "check first"
	Keeps string `json:"keeps,omitempty"`
	// Actions: delete, compress (kept, smaller) or restore.
	Actions []string `json:"actions"`

	project string
	ref     string // docker object
}

const (
	riskRebuild = "rebuilds"
	riskCheck   = "check first"

	worktreeQuiet = 48 * time.Hour
)

// sizeOf is the space a file or tree takes on disk; hard links count once.
func sizeOf(path string) int64 {
	var total int64
	seen := map[fileID]bool{}
	filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		st := statFile(p, info)
		if st.nlink > 1 {
			if seen[st.id] {
				return nil
			}
			seen[st.id] = true
		}
		total += st.allocated
		return nil
	})
	return total
}

func modTime(path string) time.Time {
	info, err := os.Lstat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// Suggest looks for superseded builds and duplicated caches.
func (e Env) Suggest(ctx context.Context) ([]Suggestion, error) {
	c, err := e.Load()
	if err != nil {
		return nil, err
	}
	var out []Suggestion
	add := func(s Suggestion) {
		if ignored(c, s.Path) {
			return
		}
		if s.Size = sizeOf(s.Path); s.Size == 0 {
			return
		}
		sum := sha256.Sum256([]byte(s.Kind + "\x00" + s.Path))
		s.ID = hex.EncodeToString(sum[:4])
		s.Actions = []string{"delete"}
		out = append(out, s)
	}
	// Deleting inside a compressed cache frees nothing until it is merged.
	caches := slices.DeleteFunc(Detect(e, c), func(c Cache) bool { _, ok := e.live(c.Path); return ok })
	idle := time.Duration(c.IdleDays) * 24 * time.Hour
	for _, cache := range caches {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if cache.Kind == "cargo-target" && cache.Proof != "" {
			oldIncremental(cache, add)
			staleProfiles(cache, idle, add)
		}
		if cache.Project != "" {
			for _, dir := range []string{"dist", "release", "releases", "out", filepath.Join("build", "outputs")} {
				oldArtifacts(filepath.Join(cache.Project, dir), cache.Project, add)
			}
		}
	}
	duplicates(caches, add)
	// What an unlucky moment left behind: see recover and Archive.
	busyWith := pending{}
	_ = readJSON(e.pendingFile(), &busyWith)
	for _, cache := range caches {
		if old := cache.Path + suffixAside; realDir(old) && busyWith.Path != cache.Path {
			add(Suggestion{Kind: "leftover", Path: old, project: cache.Project, Risk: riskCheck,
				Why: "a build replaced this folder while cachezip was changing it", Keeps: cache.Path})
		}
	}
	for _, it := range e.archivedItems(c) {
		if m := e.archiveBase(it.Path) + ".json"; exists(it.Path) && busyWith.Path != it.Path {
			sum := sha256.Sum256([]byte("old-archive\x00" + it.Path))
			out = append(out, Suggestion{ID: hex.EncodeToString(sum[:4]), Kind: "old-archive", Path: it.Path, Size: it.Size + sizeOf(m), Risk: riskCheck,
				Why: "archive from " + it.LastActive.Format(time.DateOnly) + "; a build has made the folder again since", Keeps: it.Path, Actions: []string{"delete"}})
		}
	}
	// Gradle keeps every version it has ever run.
	oldVersions(filepath.Join(e.Home, ".gradle", "wrapper", "dists"), "Gradle distribution", riskRebuild, 2, nil, add)
	oldVersions(filepath.Join(e.Home, ".gradle", "caches"), "Gradle version cache", riskRebuild, 2, nil, add)
	// Locally installed builds: keep the two newest and anything a link points at.
	opt := filepath.Join(e.Home, ".local", "opt")
	oldVersions(opt, "installed build", riskCheck, 2, linkTargets(opt, filepath.Join(e.Home, ".local", "bin")), add)

	seen := map[string]bool{}
	out = append(out, e.dockerSuggestions(ctx)...)
	out = slices.DeleteFunc(out, func(s Suggestion) bool {
		dup := seen[s.Kind+s.Path]
		seen[s.Kind+s.Path] = true
		return dup
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out, nil
}

var incrementalName = regexp.MustCompile(`^(.+)-[0-9a-z]{8,}$`)

// oldIncremental keeps the two newest incremental states of each crate.
func oldIncremental(c Cache, add func(Suggestion)) {
	dirs, _ := filepath.Glob(filepath.Join(c.Path, "*", "incremental"))
	more, _ := filepath.Glob(filepath.Join(c.Path, "*", "*", "incremental"))
	for _, dir := range append(dirs, more...) {
		groups := map[string][]string{}
		entries, _ := os.ReadDir(dir)
		for _, en := range entries {
			if m := incrementalName.FindStringSubmatch(en.Name()); m != nil && en.IsDir() {
				groups[m[1]] = append(groups[m[1]], filepath.Join(dir, en.Name()))
			}
		}
		for crate, list := range groups {
			sort.Slice(list, func(i, j int) bool { return modTime(list[i]).After(modTime(list[j])) })
			for _, old := range list[min(2, len(list)):] {
				add(Suggestion{Kind: "old-build-state", Path: old, project: c.Project, Risk: riskRebuild,
					Why: "older incremental state of " + crate, Keeps: "the two newest"})
			}
		}
	}
}

// newest is the latest write in a tree, looking a few levels down.
func newest(path string) time.Time {
	var t time.Time
	filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if m := modTime(p); m.After(t) {
			t = m
		}
		rel, _ := filepath.Rel(path, p)
		if d.IsDir() && strings.Count(rel, string(filepath.Separator)) >= 2 {
			return fs.SkipDir
		}
		return nil
	})
	return t
}

// staleProfiles finds cargo profiles and targets left behind by newer builds.
func staleProfiles(c Cache, idle time.Duration, add func(Suggestion)) {
	entries, _ := os.ReadDir(c.Path)
	times := map[string]time.Time{}
	var latest time.Time
	for _, en := range entries {
		if en.IsDir() && en.Name() != "tmp" {
			p := filepath.Join(c.Path, en.Name())
			times[p] = newest(p)
			if times[p].After(latest) {
				latest = times[p]
			}
		}
	}
	for p, t := range times {
		if latest.Sub(t) > idle {
			add(Suggestion{Kind: "stale-build", Path: p, project: c.Project, Risk: riskRebuild,
				Why: fmt.Sprintf("not built for %d days while another build here is newer", int(latest.Sub(t).Hours()/24))})
		}
	}
}

// identity says which project a checkout is: its git remote, else its package name.
func identity(project string) string {
	git := filepath.Join(project, ".git")
	if b, err := os.ReadFile(git); err == nil { // a linked worktree
		dir := strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir:"))
		if i := strings.Index(filepath.ToSlash(dir), "/worktrees/"); i > 0 {
			git = dir[:i]
		}
	}
	if b, err := os.ReadFile(filepath.Join(git, "config")); err == nil {
		if m := regexp.MustCompile(`(?m)^\s*url\s*=\s*(\S+)`).FindSubmatch(b); m != nil {
			return "repository " + strings.TrimSuffix(filepath.Base(string(m[1])), ".git") + "\x00" + string(m[1])
		}
	}
	var pkg struct{ Name string }
	if b, err := os.ReadFile(filepath.Join(project, "package.json")); err == nil && json.Unmarshal(b, &pkg) == nil && pkg.Name != "" {
		return "package " + pkg.Name
	}
	if b, err := os.ReadFile(filepath.Join(project, "Cargo.toml")); err == nil {
		if m := regexp.MustCompile(`(?m)^name\s*=\s*"([^"]+)"`).FindSubmatch(b); m != nil {
			return "crate " + string(m[1])
		}
	}
	return ""
}

// duplicates finds the same kind of cache in several checkouts of one project.
func duplicates(caches []Cache, add func(Suggestion)) {
	groups := map[string][]Cache{}
	for _, c := range caches {
		if c.Project == "" || c.Proof == "" {
			continue
		}
		if id := identity(c.Project); id != "" {
			// The place inside the repository must match too: monorepo packages differ.
			key := c.Kind + "\x00" + id + "\x00" + filepath.Base(c.Project)
			if strings.HasPrefix(id, "repository ") && exists(c.Project, ".git") {
				key = c.Kind + "\x00" + id
			}
			groups[key] = append(groups[key], c)
		}
	}
	for key, list := range groups {
		if len(list) < 2 {
			continue
		}
		sort.Slice(list, func(i, j int) bool { return newestSource(list[i].Project).After(newestSource(list[j].Project)) })
		name, _, _ := strings.Cut(strings.SplitN(key, "\x00", 2)[1], "\x00")
		for _, old := range list[1:] {
			// Agents work in several worktrees at once: only quiet ones are leftovers.
			if inWorktree(old.Project) && (time.Since(newestSource(old.Project)) < worktreeQuiet || time.Since(newest(old.Path)) < worktreeQuiet) {
				continue
			}
			add(Suggestion{Kind: "duplicate-cache", Path: old.Path, project: old.Project, Risk: riskRebuild,
				Why: "another checkout of " + name + " was worked on more recently", Keeps: list[0].Path})
		}
	}
}

var version = regexp.MustCompile(`^(.*?)[-_ ]?v?(\d+(?:\.\d+)+|\d{8}(?:[-_]?\d{4,6})?)(.*)$`)

// compareVersions orders dotted or dated versions.
func compareVersions(a, b string) int {
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
	}
	x, y := split(a), split(b)
	for i := 0; i < len(x) && i < len(y); i++ {
		n, _ := strconv.Atoi(x[i])
		m, _ := strconv.Atoi(y[i])
		if n != m {
			return n - m
		}
	}
	return len(x) - len(y)
}

// oldVersions groups the entries of dir that differ only by version and offers
// all but the newest ones.
func oldVersions(dir, what, risk string, keep int, pinned map[string]bool, add func(Suggestion)) {
	entries, _ := os.ReadDir(dir)
	type item struct{ path, ver string }
	groups := map[string][]item{}
	for _, en := range entries {
		m := version.FindStringSubmatch(en.Name())
		if m == nil || en.Type()&fs.ModeSymlink != 0 {
			continue
		}
		// The same name and extension, whatever the version in between.
		key := m[1] + "\x00" + filepath.Ext(m[3])
		if !en.IsDir() {
			key = "f" + key
		}
		groups[key] = append(groups[key], item{filepath.Join(dir, en.Name()), m[2]})
	}
	for _, list := range groups {
		if len(list) <= keep {
			continue
		}
		sort.Slice(list, func(i, j int) bool { return compareVersions(list[i].ver, list[j].ver) > 0 })
		for _, old := range list[keep:] {
			if !pinned[old.path] {
				add(Suggestion{Kind: "old-version", Path: old.path, Risk: risk,
					Why: fmt.Sprintf("older %s; %s is newer", what, filepath.Base(list[0].path)), Keeps: fmt.Sprintf("the %d newest", keep)})
			}
		}
	}
}

func oldArtifacts(dir, project string, add func(Suggestion)) {
	oldVersions(dir, "build output", riskCheck, 2, nil, func(s Suggestion) {
		s.project = project
		add(s)
	})
}

// linkTargets are the entries of root that some symlink in the folders points into.
func linkTargets(root string, dirs ...string) map[string]bool {
	out := map[string]bool{}
	for _, d := range append(dirs, root) {
		entries, _ := os.ReadDir(d)
		for _, en := range entries {
			target, err := filepath.EvalSymlinks(filepath.Join(d, en.Name()))
			if err != nil || en.Type()&fs.ModeSymlink == 0 {
				continue
			}
			if rel, err := filepath.Rel(resolve(root), target); err == nil && filepath.IsLocal(rel) {
				first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
				out[filepath.Join(root, first)] = true
			}
		}
	}
	return out
}

// suggestion looks one up afresh.
func (e Env) suggestion(ctx context.Context, id string) (Suggestion, error) {
	all, err := e.Suggest(ctx)
	if err != nil {
		return Suggestion{}, err
	}
	i := slices.IndexFunc(all, func(s Suggestion) bool { return s.ID == id })
	if i < 0 {
		return Suggestion{}, errors.New("no such suggestion any more; list them again")
	}
	return all[i], nil
}

// RemoveSuggestion deletes one suggestion. It is looked up again first, so only
// something that still qualifies can be removed. The caller must have the
// user's confirmation.
func (e Env) RemoveSuggestion(ctx context.Context, id string) (Suggestion, error) {
	s, err := e.suggestion(ctx, id)
	if err != nil {
		return s, err
	}
	return s, e.removeFound(ctx, s)
}

func (e Env) removeFound(ctx context.Context, s Suggestion) error {
	if !slices.Contains(s.Actions, "delete") {
		return errors.New("restore it instead")
	}
	if strings.HasPrefix(s.Kind, "docker-") {
		unlock, err := e.lock()
		if err != nil {
			return err
		}
		defer unlock()
		return e.removeDocker(ctx, s)
	}
	if s.Kind == "old-archive" { // only ever the archive, never the folder
		unlock, err := e.lock()
		if err != nil {
			return err
		}
		defer unlock()
		if !exists(s.Path) {
			return errors.New("the folder is gone, so the archive is the only copy; it was kept")
		}
		dropArchive(e.archiveBase(s.Path))
		return nil
	}
	info, err := os.Lstat(s.Path)
	if err != nil {
		return err
	}
	cache := Cache{Path: s.Path, Project: s.project, Kind: s.Kind, Proof: s.Why}
	if info.IsDir() {
		return e.Clean(cache)
	}
	if err := safeRoot(e, s.Path); err != nil {
		return err
	}
	unlock, err := e.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if r := BusyReason(cache); r != "" {
		return errors.New("busy: " + r)
	}
	return os.Remove(s.Path)
}
