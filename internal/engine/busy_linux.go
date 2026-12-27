package engine

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func listProcesses() ([]Proc, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var out []Proc
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		cmd, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err != nil {
			continue
		}
		p := Proc{PID: pid, Cmd: strings.TrimSpace(strings.ReplaceAll(string(cmd), "\x00", " "))}
		p.Cwd, _ = os.Readlink(filepath.Join(dir, "cwd"))
		if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil {
			p.Paths = append(p.Paths, exe)
		}
		if fds, err := os.ReadDir(filepath.Join(dir, "fd")); err == nil {
			for _, fd := range fds {
				if t, err := os.Readlink(filepath.Join(dir, "fd", fd.Name())); err == nil && filepath.IsAbs(t) {
					p.Paths = append(p.Paths, t)
				}
			}
		}
		if f, err := os.Open(filepath.Join(dir, "maps")); err == nil {
			s := bufio.NewScanner(f)
			last := ""
			for s.Scan() {
				if i := strings.IndexByte(s.Text(), '/'); i >= 0 && s.Text()[i:] != last {
					last = s.Text()[i:]
					p.Paths = append(p.Paths, last)
				}
			}
			f.Close()
		}
		out = append(out, p)
	}
	return out, nil
}
