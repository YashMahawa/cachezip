package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Cache is one folder the tool knows how to treat.
type Cache struct {
	Path    string `json:"path"`
	Project string `json:"project,omitempty"`
	Kind    string `json:"kind"`
	// Proof says why the folder can be rebuilt. Empty means unproven.
	Proof string `json:"proof,omitempty"`
}

func exists(parts ...string) bool {
	_, err := os.Lstat(filepath.Join(parts...))
	return err == nil
}

func realDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func firstExisting(dir string, names ...string) string {
	for _, n := range names {
		if exists(dir, n) {
			return n
		}
	}
	return ""
}

// projectCaches returns the caches that belong directly to dir.
func projectCaches(dir string) []Cache {
	var out []Cache
	add := func(name, kind, proof string) {
		p := filepath.Join(dir, name)
		if realDir(p) {
			out = append(out, Cache{Path: p, Project: dir, Kind: kind, Proof: proof})
		}
	}
	if exists(dir, "Cargo.toml") {
		proof := ""
		if firstExisting(filepath.Join(dir, "target"), "CACHEDIR.TAG", ".rustc_info.json") != "" {
			proof = "cargo output beside Cargo.toml"
		}
		add("target", "cargo-target", proof)
	}
	if exists(dir, "package.json") {
		proof := ""
		if lock := firstExisting(dir, "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb", "bun.lock"); lock != "" {
			proof = "reinstallable from " + lock
		}
		add("node_modules", "node-modules", proof)
	}
	if g := firstExisting(dir, "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"); g != "" {
		add(".gradle", "gradle-project", "Gradle state beside "+g)
		proof := ""
		if firstExisting(filepath.Join(dir, "build"), "intermediates", "classes", "tmp") != "" {
			proof = "Gradle output beside " + g
		}
		add("build", "gradle-build", proof)
	}
	for _, name := range []string{".venv", "venv"} {
		if exists(dir, name, "pyvenv.cfg") {
			proof := ""
			if lock := firstExisting(dir, "uv.lock", "poetry.lock", "Pipfile.lock", "requirements.txt"); lock != "" {
				proof = "reinstallable from " + lock
			}
			add(name, "venv", proof)
		}
	}
	return out
}

// globalCaches are well-known shared caches under home.
func globalCaches(home string) []Cache {
	var out []Cache
	add := func(kind, proof string, pattern ...string) {
		matches, _ := filepath.Glob(filepath.Join(append([]string{home}, pattern...)...))
		for _, m := range matches {
			if realDir(m) {
				out = append(out, Cache{Path: m, Kind: kind, Proof: proof})
			}
		}
	}
	add("cargo-registry", "downloaded crates", ".cargo", "registry")
	add("cargo-git", "cloned dependencies", ".cargo", "git")
	add("cargo-target", "shared cargo output", ".cache", "cargo-targets", "*")
	add("gradle-cache", "downloaded and derived Gradle files", ".gradle", "caches")
	add("npm-cache", "downloaded packages", ".npm", "_cacache")
	add("go-mod", "downloaded modules", "go", "pkg", "mod")
	switch runtime.GOOS {
	case "darwin":
		add("derived-data", "Xcode build output", "Library", "Developer", "Xcode", "DerivedData", "*")
		add("go-build", "Go build cache", "Library", "Caches", "go-build")
		add("cargo-xwin", "downloaded Windows SDK", "Library", "Caches", "cargo-xwin")
	case "windows":
		add("go-build", "Go build cache", "AppData", "Local", "go-build")
		add("npm-cache", "downloaded packages", "AppData", "Local", "npm-cache", "_cacache")
	default:
		add("go-build", "Go build cache", ".cache", "go-build")
	}
	return out
}

// custom is a folder the user added; only a cache marker proves it rebuildable.
func custom(p string) Cache {
	c := Cache{Path: p, Kind: "custom"}
	if m := firstExisting(p, "CACHEDIR.TAG", ".rustc_info.json"); m != "" {
		c.Proof = "marked as a cache by " + m
	}
	return c
}

const maxDepth = 7

var skipNames = []string{"node_modules", "target", "Library", "AppData", "Applications", "snap"}

// agentDirs are hidden folders where coding agents keep checkouts of a project,
// each with build caches of its own. Only their "worktrees" folder is entered.
var agentDirs = []string{".claude", ".codex", ".cursor"}

// hiddenOK says whether the search may enter dir although it, or its parent, is hidden.
func hiddenOK(dir string) bool {
	name, parent := filepath.Base(dir), filepath.Base(filepath.Dir(dir))
	if slices.Contains(agentDirs, parent) {
		return name == "worktrees"
	}
	return !strings.HasPrefix(name, ".") || name == ".worktrees" || slices.Contains(agentDirs, name)
}

// depthIn counts folders below root, starting again inside a worktrees folder.
func depthIn(root, dir string) int {
	rel, _ := filepath.Rel(root, dir)
	parts := strings.Split(rel, string(filepath.Separator))
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] == "worktrees" || parts[i] == ".worktrees" {
			return len(parts) - 1 - i
		}
	}
	return len(parts) - 1
}

// inWorktree reports whether dir is a linked checkout, as agents make for a task.
func inWorktree(dir string) bool {
	for d := dir; ; d = filepath.Dir(d) {
		if info, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return !info.IsDir()
		}
		if d == filepath.Dir(d) {
			return false
		}
	}
}

// Detect finds caches under the configured roots plus the shared and extra ones.
func Detect(env Env, c Config) []Cache {
	seen := map[string]bool{}
	var out []Cache
	add := func(found ...Cache) {
		for _, f := range found {
			if !seen[f.Path] && !ignored(c, f.Path) {
				seen[f.Path] = true
				out = append(out, f)
			}
		}
	}
	add(globalCaches(env.Home)...)
	for _, x := range c.Extra {
		if p, err := filepath.Abs(x); err == nil && realDir(p) && safeRoot(env, p) == nil {
			add(custom(p))
		}
	}
	for _, root := range c.Roots {
		root = filepath.Clean(root)
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			name := d.Name()
			if path != root {
				if !hiddenOK(path) || slices.Contains(skipNames, name) || seen[path] || ignored(c, path) {
					return fs.SkipDir
				}
				if depthIn(root, path) >= maxDepth {
					return fs.SkipDir
				}
			}
			add(projectCaches(path)...)
			if seen[path] {
				return fs.SkipDir
			}
			return nil
		})
	}
	return out
}

func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func ignored(c Config, path string) bool {
	return slices.ContainsFunc(c.Ignore, func(i string) bool { return within(path, i) })
}
