package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Proc is what the busy check needs to know about one process.
type Proc struct {
	PID   int
	Cmd   string
	Cwd   string
	Paths []string // open files, mapped files, executable
}

// buildCommand matches tools that are building or installing right now.
var buildCommand = regexp.MustCompile(`(?i)(^|[/\\])(cargo|rustc|cargo-xwin|lld-link|xcodebuild|swift-build|swiftc|swift-frontend|ninja|cmake|make|gmake|javac|kotlinc|gcc|g\+\+|cc1|cc1plus|clang|clang\+\+|collect2|ld|lld|mold|msbuild|cl|link|gradle|mvn|bazel|sccache-dist)(\.exe)?("?\s|"?$)` +
	`|GradleWrapperMain|org\.gradle\.launcher\.GradleMain|org\.codehaus\.plexus\.classworlds\.launcher` +
	`|(^|[/\\])dotnet(\.exe)? (build|test|run|publish|restore)\b` +
	`|(^|[/\\\s])(vite|next|webpack|turbo|nx|tsc)(\.js|\.cmd)?("?\s)(build|run|-p|--build|-b)\b` +
	`| -m (pip|build|venv) ` +
	`|(^|[/\\])go(\.exe)? (build|test|run|install|mod)\b` +
	`|(^|[/\\\s])(npm|pnpm|yarn|bun)(-cli\.js|\.cjs|\.js|\.cmd)? (ci|install|i|add|build|update)\b` +
	`|(^|[/\\])(pip3?|uv|poetry)(\.exe)? (install|sync|add)\b` +
	`|remotion (render|still)`)

var shells = []string{"bash", "zsh", "fish", "sh", "dash", "pwsh", "pwsh.exe", "powershell.exe", "cmd.exe", "-bash", "-zsh", "-fish"}

// processes is replaceable in tests.
var processes = listProcesses

// BusyReason says why the cache must not be touched now, or "" if it may be.
// Any doubt, including failure to list processes, counts as busy.
func BusyReason(c Cache) string {
	procs, err := processes()
	if err != nil {
		return "cannot check running processes: " + err.Error()
	}
	return busyIn(c, procs, os.Getpid())
}

// BusyFor is what an action on c would be refused for now.
func BusyFor(c Cache, archived bool) string {
	if archived {
		return buildingIn(c)
	}
	return BusyReason(c)
}

// buildingIn is for restoring: a build in the project, or one started from it,
// is about to create the folder. Editors, servers and agents may stay.
func buildingIn(c Cache) string {
	procs, err := processes()
	if err != nil {
		return "cannot check running processes: " + err.Error()
	}
	return buildIn(c, procs, os.Getpid())
}

func buildIn(c Cache, procs []Proc, self int) string {
	if c.Project == "" {
		return ""
	}
	project := resolve(c.Project)
	for _, p := range procs {
		if p.PID == self || p.Cwd == "" || !within(p.Cwd, project) || !buildCommand.MatchString(p.Cmd) {
			continue
		}
		if name := filepath.Base(strings.Trim(strings.Fields(p.Cmd)[0], `"`)); !strings.HasPrefix(name, "cachezip") && !slices.Contains(shells, name) {
			return fmt.Sprintf("a build is running in the project (%s, pid %d)", name, p.PID)
		}
	}
	return ""
}

// Builds in containers, virtual machines or unknown tools do not show in the
// process list, but their writes do.
const writtenNow = "something wrote to it less than a minute ago; try again shortly"

// quietFor is how long a folder must have been left alone. Replaceable in tests.
var quietFor = time.Minute

func recent(t time.Time) bool {
	age := time.Since(t)
	return age < quietFor && age > -quietFor // files dated in the future say nothing
}

func justWritten(entries []Entry) string {
	for _, en := range entries {
		if recent(time.Unix(0, en.MTime)) {
			return writtenNow
		}
	}
	return ""
}

func busyIn(c Cache, procs []Proc, self int) string {
	cache := resolve(c.Path)
	project := ""
	if c.Project != "" {
		project = resolve(c.Project)
	}
	for _, p := range procs {
		if p.PID == self {
			continue
		}
		args := strings.Fields(p.Cmd)
		name := "process"
		if len(args) > 0 {
			name = filepath.Base(strings.Trim(args[0], `"`))
		}
		// `cachezip run -- cargo build` must not count as cargo before it starts it.
		// Nor do the helpers that serve a compressed cache.
		if strings.HasPrefix(name, "cachezip") || name == "fuse-overlayfs" || name == "squashfuse_ll" {
			continue
		}
		if ownLauncher(args) {
			continue
		}
		// A shell only mentions the tools it starts; those are listed themselves.
		if buildCommand.MatchString(p.Cmd) && !slices.Contains(shells, name) && concerns(p, project) {
			return fmt.Sprintf("a build or install is running (%s, pid %d)", name, p.PID)
		}
		for _, path := range p.Paths {
			if within(path, cache) {
				return fmt.Sprintf("%s (pid %d) has files open in it", name, p.PID)
			}
		}
		if p.Cwd != "" && within(p.Cwd, cache) {
			return fmt.Sprintf("%s (pid %d) is running inside it", name, p.PID)
		}
		if strings.Contains(slashed(p.Cmd), slashed(c.Path)+"/") {
			return fmt.Sprintf("%s (pid %d) was started with files from it", name, p.PID)
		}
		if project != "" && p.Cwd != "" && within(p.Cwd, project) && !slices.Contains(shells, name) {
			return fmt.Sprintf("%s (pid %d) is running in the project", name, p.PID)
		}
	}
	return ""
}

// concerns reports whether a build may use the caches of a project. One that is
// surely elsewhere does not: with agents at work, something always builds.
// Shared caches have no project, so every build concerns them. A build elsewhere
// that writes here all the same shows by its open files and fresh writes.
func concerns(p Proc, project string) bool {
	return project == "" || p.Cwd == "" || within(p.Cwd, project) || within(project, p.Cwd) ||
		strings.Contains(slashed(p.Cmd), slashed(project))
}

// ownLauncher recognises what npm and npx keep running around cachezip itself.
func ownLauncher(args []string) bool {
	if len(args) < 2 {
		return false
	}
	runs := false
	for _, a := range args[:min(len(args), 5)] {
		base, _, _ := strings.Cut(filepath.Base(slashed(strings.Trim(a, `"'`))), "@")
		switch base {
		case "exec", "x", "dlx", "npx", "npx-cli.js", "bunx", "node", "node.exe":
			runs = true
		case "cachezip", "cachezip.js", "cachezip.cmd":
			return runs
		}
	}
	return false
}

// slashed makes command lines comparable: Windows mixes separators and ignores case.
func slashed(s string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(filepath.ToSlash(s))
	}
	return s
}

func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}
