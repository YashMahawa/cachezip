package mcp

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YashMahawa/cachezip/internal/engine"
)

func TestServe(t *testing.T) {
	home := t.TempDir()
	env := engine.Env{Home: home, ConfigDir: filepath.Join(home, ".c"), StateDir: filepath.Join(home, ".s")}
	target := filepath.Join(home, "p", "target")
	os.MkdirAll(target, 0o755)
	os.WriteFile(filepath.Join(home, "p", "Cargo.toml"), nil, 0o644)
	os.WriteFile(filepath.Join(target, "CACHEDIR.TAG"), []byte("x"), 0o644)
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"clean","arguments":{"path":"` + filepath.ToSlash(target) + `","confirm":false}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"set_setting","arguments":{"key":"accent","value":"blue"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"set_setting","arguments":{"key":"background","value":"on"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"nope"}`,
		`garbage`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"advice","arguments":{"path":"` + filepath.ToSlash(target) + `"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"mount_all","arguments":{}}}`,
	}, "\n")
	var out bytes.Buffer
	if err := Serve(context.Background(), env, strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 9 {
		t.Fatal(out.String())
	}
	for i, want := range []string{`"2025-03-26"`, `"remove_suggestion"`, `confirm=true`, `"isError":false`, `confirm=true`, `-32601`, `-32700`, `know_first`, `"isError":false`} {
		if !strings.Contains(lines[i], want) {
			t.Errorf("line %d lacks %s: %s", i, want, lines[i])
		}
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal("deleted without confirmation")
	}
	if c, _ := env.Load(); c.Accent != "blue" {
		t.Fatal("setting not saved")
	}
}
