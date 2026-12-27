package engine

import (
	"encoding/json"
	"os/exec"
)

// Windows does not expose other processes' open files cheaply, so this lists
// command lines only. Archive and clean also rename the folder first, which
// Windows refuses while anything inside it is open.
func listProcesses() ([]Proc, error) {
	out, err := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"[Console]::OutputEncoding=[Text.Encoding]::UTF8; @(Get-CimInstance Win32_Process | Select-Object ProcessId,CommandLine,ExecutablePath) | ConvertTo-Json -Compress").Output()
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ProcessID      int `json:"ProcessId"`
		CommandLine    string
		ExecutablePath string
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, err
	}
	procs := make([]Proc, 0, len(raw))
	for _, r := range raw {
		p := Proc{PID: r.ProcessID, Cmd: r.CommandLine}
		if r.ExecutablePath != "" {
			p.Paths = []string{r.ExecutablePath}
		}
		procs = append(procs, p)
	}
	return procs, nil
}
