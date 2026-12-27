package engine

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func listProcesses() ([]Proc, error) {
	ps, err := exec.Command("/bin/ps", "-axww", "-o", "pid=,command=").Output()
	if err != nil {
		return nil, err
	}
	byPID := map[int]*Proc{}
	for _, line := range strings.Split(string(ps), "\n") {
		num, cmd, ok := strings.Cut(strings.TrimSpace(line), " ")
		if pid, err := strconv.Atoi(num); ok && err == nil {
			byPID[pid] = &Proc{PID: pid, Cmd: strings.TrimSpace(cmd)}
		}
	}
	// lsof exits 1 when some files cannot be listed; its output is still usable.
	lsof, err := exec.Command("/usr/sbin/lsof", "-n", "-P", "-w", "-u", strconv.Itoa(os.Getuid()), "-Fpfn").Output()
	if len(lsof) == 0 && err != nil {
		return nil, err
	}
	var cur *Proc
	fd := ""
	for _, line := range strings.Split(string(lsof), "\n") {
		if line == "" {
			continue
		}
		switch v := line[1:]; line[0] {
		case 'p':
			pid, _ := strconv.Atoi(v)
			cur = byPID[pid]
		case 'f':
			fd = v
		case 'n':
			if cur == nil || !strings.HasPrefix(v, "/") {
				continue
			}
			if fd == "cwd" {
				cur.Cwd = v
			} else {
				cur.Paths = append(cur.Paths, v)
			}
		}
	}
	out := make([]Proc, 0, len(byPID))
	for _, p := range byPID {
		out = append(out, *p)
	}
	return out, nil
}
