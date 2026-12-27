// Command cachezip keeps build caches compressed.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/YashMahawa/cachezip/internal/engine"
	"github.com/YashMahawa/cachezip/internal/mcp"
	"github.com/YashMahawa/cachezip/internal/tui"
)

const help = `cachezip keeps build caches small. With no command it opens the TUI.

Look
  list [--json] [--fresh|--cached]  build caches: size, expected saving, last use
                                  (measures what changed; --fresh everything, --cached nothing)
  compressed [--json]             what is compressed, its size unpacked, and whether it fits
  busy <path>                     is anything using it?
  suggest [--json]                superseded builds and duplicate caches

  disk [--json]                   how this disk can save space, and what would improve it

Act
  free [--yes]                    everything worth doing in one go: shows the plan, --yes does it
                                  (compresses or archives; never deletes, skips what is in use)
  mode <path> compress|archive|leave   remember a choice (changes no files)
  compress <path>...              keep it usable but compressed; run again for new files
                                  (by the disk on APFS, NTFS, Btrfs; a mount on other Linux disks)
  mount                           mount compressed caches again, as after a restart
  archive <path> [--unproven] [--in-place=true|false]
  restore <path> [--in-place=true|false]
                                  decompress: an archive, or a folder kept compressed
  clean <path> --yes              delete a rebuildable cache
  remove <suggestion-id> --yes    delete one suggestion
  compress-image <id> --yes       Docker: keep an unused image as a zstd archive
  restore-image <id>              Docker: load it back
                                  archive, restore, clean, remove and mode take several too
  auto                            apply chosen modes now

Builds
  run -- <command...>             restore what the command needs, then run it
  restore-for -- <command...>     only restore it
  hook bash|zsh|fish|powershell   shell functions that use "run"

  version

Preferences
  settings                        show every setting
  settings <key> <value>
  settings folders|extra|ignore add|remove <dir>
  setup                           the introduction again
  schedule show|install|remove    the background job

Agents
  skill                           which AI agents know how to use cachezip
  skill add|remove <agent>|all    teach one: claude-code, codex, cursor, gemini, copilot, opencode...
  mcp                             serve the Model Context Protocol on stdio

Add --json to any command. Exit status: 0 done, 1 error, 2 usage, 3 busy.
`

func main() {
	debug.SetGCPercent(40) // favour a small footprint over speed
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:])
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		os.Exit(exit.ExitCode())
	default:
		if wantsJSON(os.Args[1:]) {
			json.NewEncoder(os.Stdout).Encode(map[string]string{"error": err.Error()})
		} else {
			fmt.Fprintln(os.Stderr, "cachezip:", err)
		}
		switch {
		case errors.Is(err, errUsage):
			os.Exit(2)
		case strings.HasPrefix(err.Error(), "busy:"), strings.HasPrefix(err.Error(), "stopped:"):
			os.Exit(3)
		}
		os.Exit(1)
	}
}

var errUsage = errors.New("bad arguments; see cachezip help")

func wantsJSON(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--json" || a == "-json" {
			return true
		}
	}
	return false
}

func run(ctx context.Context, args []string) error {
	env, err := engine.DefaultEnv()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return tui.Run(env)
	}
	cmd, args := args[0], args[1:]
	if cmd == "decompress" {
		cmd = "restore"
	}
	if cmd == "run" || cmd == "restore-for" {
		return wrap(ctx, env, args, cmd == "run")
	}

	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	cached := fs.Bool("cached", false, "use the last scan")
	fresh := fs.Bool("fresh", false, "measure everything again")
	unproven := fs.Bool("unproven", false, "archive even without proof it can be rebuilt")
	yes := fs.Bool("yes", false, "confirm deletion")
	var inPlace *bool
	fs.BoolFunc("in-place", "override the in-place setting", func(v string) error {
		b, err := strconv.ParseBool(v)
		inPlace = &b
		return err
	})
	var flags []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
		}
	}
	var pos []string
	for { // allow flags after the path
		if err := fs.Parse(args); err != nil {
			return errUsage
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	env.InPlaceArchive, env.InPlaceRestore = inPlace, inPlace
	out := func(v any, text string) error {
		if *asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(v)
		}
		fmt.Println(text)
		return nil
	}
	arg := func(n int) error {
		if len(pos) != n {
			return errUsage
		}
		return nil
	}
	cache := func() (engine.Cache, error) {
		if err := arg(1); err != nil {
			return engine.Cache{}, err
		}
		return env.Lookup(pos[0])
	}

	// Several folders at once: each is handled, and reported, on its own.
	if n := map[string]int{"compress": 1, "archive": 1, "restore": 1, "clean": 1, "remove": 1, "mode": 2}[cmd]; n > 0 && len(pos) > n {
		paths, last := pos[:len(pos)-n+1], pos[len(pos)-n+1:]
		var failed error
		for _, p := range paths {
			if err := run(ctx, slices.Concat([]string{cmd, p}, last, flags)); err != nil {
				failed = err
				fmt.Fprintf(os.Stderr, "cachezip: %s: %v\n", p, err)
			}
		}
		return failed
	}

	switch cmd {
	case "version", "-v", "--version":
		return out(map[string]string{"version": engine.Version}, "cachezip "+engine.Version)
	case "disk":
		d := env.Disk(env.Home)
		text := "method:  " + d.Method
		if d.Method == "" {
			text = "method:  archive only"
		}
		text += "\nadvice:  " + d.Advice
		if d.Install != "" {
			text += "\ninstall: " + d.Install
		}
		return out(d, text)
	case "free":
		if err := arg(0); err != nil {
			return err
		}
		return free(ctx, env, *yes, *asJSON, out)
	case "help", "-h", "--help":
		fmt.Print(help)
		return nil
	case "list":
		var items []engine.Item
		find := env.Scan
		if *fresh {
			find = env.Rescan
		}
		if *cached {
			items, _ = env.Cached()
		} else if items, err = find(ctx, nil); err != nil {
			return err
		}
		if *asJSON {
			if items == nil {
				items = []engine.Item{}
			}
			return out(items, "")
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "SIZE\tSAVES ~\tLAST USE\tUSE\tMODE\tREBUILDABLE\tPATH")
		for _, it := range items {
			mode := it.Mode
			if mode == "" {
				mode = "-"
			}
			proof := "unproven"
			if it.Proof != "" {
				proof = "yes"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", engine.Bytes(it.Size), engine.Bytes(it.Saving),
				it.LastActive.Format(time.DateOnly), it.Usage, mode, proof, it.Path)
		}
		return w.Flush()
	case "compressed":
		list, err := env.Compressed(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return out(list, "")
		}
		if len(list) == 0 {
			fmt.Println("nothing is compressed")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NOW\tUNPACKED\tFREE AFTER\tROOM\tPATH")
		for _, u := range list {
			room := "fits"
			if u.Tight {
				room = "fits, but tight"
			} else if !u.Fits {
				room = u.Why
			}
			name := u.Path
			if u.ID != "" {
				name += " (restore-image " + u.ID + ")"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", engine.Bytes(u.Now), engine.Bytes(u.Unpacked), engine.Bytes(u.FreeAfter), room, name)
		}
		if err := w.Flush(); err != nil {
			return err
		}
		fit, after := engine.FitAll(list)
		fmt.Printf("\n%d of %d would fit one after another, leaving %s free\n", fit, len(list), engine.Bytes(after))
		return nil
	case "mode":
		if err := arg(2); err != nil {
			return err
		}
		if err := env.SetMode(pos[0], pos[1]); err != nil {
			return err
		}
		return out(map[string]string{"path": pos[0], "mode": pos[1]}, "mode saved: "+pos[1])
	case "compress":
		c, err := cache()
		if err != nil {
			return err
		}
		if engine.UsesMount(c.Path) && !env.IsLive(c.Path) {
			for _, line := range env.Advice(engine.Item{Cache: c}, "compress") {
				fmt.Fprintln(os.Stderr, "note:", line)
			}
		}
		ctx, end := show(ctx, "compressing", c.Path, *asJSON)
		r, err := env.Compress(ctx, c, nil)
		end()
		if err != nil {
			return err
		}
		return out(r, fmt.Sprintf("compressed %d files (%d failed, %d hard links skipped), freed %s", r.Files, r.Failed, r.Skipped, engine.Bytes(r.Before-r.After)))
	case "archive":
		c, err := cache()
		if err != nil {
			return err
		}
		if inPlace != nil && *inPlace && !engine.InPlaceArchiveOffered(c.Path) {
			return errors.New("in-place archive needs APFS, Btrfs or NTFS; in-place restore works here")
		}
		ctx, end := show(ctx, "archiving", c.Path, *asJSON)
		m, err := env.Archive(ctx, c, *unproven)
		end()
		if err != nil {
			return err
		}
		return out(map[string]any{"path": c.Path, "bytes": m.Bytes, "packed_bytes": m.Packed},
			fmt.Sprintf("archived %s into %s", engine.Bytes(m.Bytes), engine.Bytes(m.Packed)))
	case "restore":
		if err := arg(1); err != nil {
			return err
		}
		ctx, end := show(ctx, "restoring", pos[0], *asJSON)
		err := env.RestoreAndMark(ctx, pos[0])
		if end(); err != nil {
			return err
		}
		return out(map[string]string{"restored": pos[0]}, "restored "+pos[0])
	case "clean":
		c, err := cache()
		if err != nil {
			return err
		}
		if !*yes {
			return fmt.Errorf("this deletes %s; rerun with --yes to confirm", c.Path)
		}
		if err := env.Clean(c); err != nil {
			return err
		}
		return out(map[string]string{"deleted": c.Path}, "deleted "+c.Path)
	case "busy":
		c, err := cache()
		if err != nil {
			return err
		}
		why := engine.BusyReason(c)
		text := why
		if why == "" {
			text = "idle"
		}
		return out(map[string]any{"busy": why != "", "reason": why}, text)
	case "mount":
		paths, err := env.MountAll(ctx)
		if err != nil {
			return err
		}
		return out(map[string]any{"mounted": paths}, fmt.Sprintf("mounted %d", len(paths)))
	case "auto":
		actions, err := env.Auto(ctx)
		if err != nil {
			return err
		}
		if actions == nil {
			actions = []engine.Action{}
		}
		var b strings.Builder
		for _, a := range actions {
			fmt.Fprintf(&b, "%s %s %s: %s\n", time.Now().Format(time.DateTime), a.Action, a.Path, a.Detail)
		}
		return out(actions, strings.TrimSuffix(b.String(), "\n"))
	case "hook":
		if err := arg(1); err != nil {
			return err
		}
		s, err := hook(pos[0])
		if err != nil {
			return err
		}
		fmt.Print(s)
		return nil
	case "schedule":
		if err := arg(1); err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		switch pos[0] {
		case "show":
			files, enable, _ := engine.Schedule(env, runtime.GOOS, exe)
			for _, f := range files {
				fmt.Printf("# %s\n%s\n", f.Path, f.Content)
			}
			for _, c := range enable {
				fmt.Println("# then:", strings.Join(c, " "))
			}
			return nil
		case "install", "remove":
			if err := engine.SetSchedule(env, exe, pos[0] == "install"); err != nil {
				return err
			}
			return out(map[string]string{"schedule": pos[0]}, "schedule "+pos[0]+": done")
		}
		return errUsage
	case "settings", "config":
		return settings(env, pos, *asJSON, out)
	case "skill", "skills":
		if len(pos) == 0 {
			var text strings.Builder
			for _, a := range env.Agents() {
				state := "-"
				if a.Installed {
					state = "installed"
				} else if a.Found {
					state = "found; not installed"
				}
				if a.Edited {
					state = "installed, changed by hand"
				}
				fmt.Fprintf(&text, "%-12s %-30s %s\n", a.Key, a.Name, state)
			}
			return out(env.Agents(), text.String()+"\ncachezip skill add all   teaches every agent found here")
		}
		if len(pos) < 2 || pos[0] != "add" && pos[0] != "remove" {
			return errUsage
		}
		for _, key := range pos[1:] {
			if err := env.Teach(key, pos[0] == "add"); err != nil {
				return err
			}
		}
		done := "Done. Start the agent again and it can use cachezip."
		if pos[0] == "remove" {
			done = "Removed."
		}
		return out(env.Agents(), done)
	case "setup":
		return tui.Setup(env)
	case "mcp":
		return mcp.Serve(ctx, env, os.Stdin, os.Stdout)
	case "suggest":
		list, err := env.Suggest(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			if list == nil {
				list = []engine.Suggestion{}
			}
			return out(list, "")
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tSIZE\tRISK\tWHY\tPATH")
		for _, s := range list {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", s.ID, engine.Bytes(s.Size), s.Risk, s.Why, s.Path)
		}
		return w.Flush()
	case "compress-image":
		if err := arg(1); err != nil {
			return err
		}
		if !*yes {
			return errors.New("this removes the image from Docker and keeps an archive; rerun with --yes to confirm")
		}
		text, err := env.CompressImage(ctx, pos[0])
		if err != nil {
			return err
		}
		return out(map[string]string{"result": text}, text)
	case "restore-image":
		if err := arg(1); err != nil {
			return err
		}
		if err := env.RestoreImage(ctx, pos[0]); err != nil {
			return err
		}
		return out(map[string]string{"restored": pos[0]}, "restored")
	case "remove":
		if err := arg(1); err != nil {
			return err
		}
		if !*yes {
			return errors.New("this deletes it permanently; rerun with --yes to confirm")
		}
		s, err := env.RemoveSuggestion(ctx, pos[0])
		if err != nil {
			return err
		}
		return out(s, "deleted "+s.Path)
	}
	return errUsage
}

func settings(env engine.Env, pos []string, asJSON bool, out func(any, string) error) error {
	// Old spelling: config root <dir>.
	if len(pos) == 2 && (pos[0] == "root" || pos[0] == "extra" || pos[0] == "ignore") {
		key := map[string]string{"root": "folders"}[pos[0]]
		if key == "" {
			key = pos[0]
		}
		pos = []string{key, "add", pos[1]}
	}
	var err error
	switch len(pos) {
	case 0:
		all, err := env.Settings()
		if err != nil {
			return err
		}
		if asJSON {
			return out(all, "")
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		for _, s := range all {
			v := s.Value
			if s.List {
				v = strings.Join(s.Values, ", ")
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", s.Key, v, s.Help)
		}
		return w.Flush()
	case 2:
		err = env.Set(pos[0], "", pos[1])
	case 3:
		err = env.Set(pos[0], pos[1], pos[2])
	default:
		return errUsage
	}
	if err != nil {
		return err
	}
	return out(map[string]string{"saved": pos[0]}, "saved "+pos[0])
}
