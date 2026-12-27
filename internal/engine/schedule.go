package engine

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const label = "dev.cachezip"

// ScheduleFile is one scheduler definition to write.
type ScheduleFile struct {
	Path, Content string
}

// Schedule describes how to run `auto` every 30 minutes on goos.
func Schedule(e Env, goos, exe string) (files []ScheduleFile, enable, disable [][]string) {
	minutes := 30
	if c, err := e.Load(); err == nil {
		minutes = c.EveryMinutes
	}
	switch goos {
	case "darwin":
		p := filepath.Join(e.Home, "Library", "LaunchAgents", label+".plist")
		esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(exe)
		files = []ScheduleFile{{p, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array><string>%s</string><string>auto</string></array>
  <key>StartInterval</key><integer>%d</integer>
  <key>ProcessType</key><string>Background</string>
  <key>LowPriorityIO</key><true/>
  <key>Nice</key><integer>15</integer>
</dict></plist>
`, label, esc, minutes*60)}}
		enable = [][]string{{"launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), p}}
		disable = [][]string{{"launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), label)}}
	case "windows":
		enable = [][]string{{"schtasks", "/Create", "/F", "/TN", label, "/SC", "MINUTE", "/MO", fmt.Sprint(minutes), "/TR", `"` + exe + `" auto`}}
		disable = [][]string{{"schtasks", "/Delete", "/F", "/TN", label}}
	default:
		dir := filepath.Join(e.Home, ".config", "systemd", "user")
		quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(exe)
		files = []ScheduleFile{
			{filepath.Join(dir, "cachezip.service"), fmt.Sprintf("[Unit]\nDescription=Keep build caches compressed\n\n[Service]\nType=oneshot\nExecStart=\"%s\" auto\nNice=15\nKillMode=process\nIOSchedulingClass=idle\nMemoryHigh=512M\n", quoted)},
			{filepath.Join(dir, "cachezip.timer"), "[Unit]\nDescription=Keep build caches compressed\n\n[Timer]\nOnStartupSec=1min\nOnUnitActiveSec=" + fmt.Sprint(minutes) + "min\n\n[Install]\nWantedBy=timers.target\n"},
		}
		enable = [][]string{{"systemctl", "--user", "daemon-reload"}, {"systemctl", "--user", "enable", "--now", "cachezip.timer"}}
		disable = [][]string{{"systemctl", "--user", "disable", "--now", "cachezip.timer"}}
	}
	return
}

// SetSchedule installs or removes the background job. Only called on explicit request.
func SetSchedule(e Env, exe string, install bool) error {
	if install {
		var err error
		if exe, err = e.lasting(exe); err != nil {
			return err
		}
	}
	files, enable, disable := Schedule(e, runtime.GOOS, exe)
	run := func(cmds [][]string) error {
		if !e.own() {
			return nil // the files are written, but nothing is switched on
		}
		for _, c := range cmds {
			if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
				return fmt.Errorf("%s: %w: %s", strings.Join(c, " "), err, out)
			}
		}
		return nil
	}
	if !install && runtime.GOOS != "windows" && !e.ScheduleInstalled() {
		return nil
	}
	if !install {
		err := run(disable)
		for _, f := range files {
			if rerr := os.Remove(f.Path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				err = errors.Join(err, rerr)
			}
		}
		return err
	}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(f.Path, []byte(f.Content), 0o644); err != nil {
			return err
		}
	}
	if runtime.GOOS == "darwin" {
		_ = run(disable)
	}
	return run(enable)
}

// own reports whether e is this account's real home. The scheduler is shared by
// the whole account, so tests and CACHEZIP_HOME must not reach it.
func (e Env) own() bool {
	home, err := os.UserHomeDir()
	return err == nil && filepath.Clean(e.Home) == filepath.Clean(home)
}

// ScheduleInstalled reports whether the background job is set up.
func (e Env) ScheduleInstalled() bool {
	if runtime.GOOS == "windows" {
		if !e.own() {
			return false
		}
		out, err := exec.Command("schtasks", "/Query", "/TN", label).Output()
		return err == nil && strings.Contains(string(out), label)
	}
	files, _, _ := Schedule(e, runtime.GOOS, "cachezip")
	return len(files) > 0 && exists(files[len(files)-1].Path)
}

// lasting is a path to this program that will still be there next week. npx
// and similar run it from a cache they clear, so then a copy is kept.
func (e Env) lasting(exe string) (string, error) {
	temporary := false
	for _, part := range strings.Split(filepath.ToSlash(exe), "/") {
		temporary = temporary || part == "_npx" || part == "dlx" || strings.HasPrefix(part, "bunx-") || strings.HasPrefix(part, "dlx-")
	}
	if !temporary {
		return exe, nil
	}
	to := filepath.Join(e.StateDir, "bin", filepath.Base(exe))
	src, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	defer src.Close()
	if err := writeFile(to, func(w io.Writer) error { _, err := io.Copy(w, src); return err }); err != nil {
		return "", err
	}
	return to, os.Chmod(to, 0o755)
}
