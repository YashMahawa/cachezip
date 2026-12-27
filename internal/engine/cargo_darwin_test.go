package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A real cargo project must not recompile after compression or a restore.
func TestCargoStaysFresh(t *testing.T) {
	cargo, err := exec.LookPath("cargo")
	if err != nil {
		t.Skip("no cargo")
	}
	env, _ := fixture(t)
	proj := filepath.Join(env.Home, "code", "real")
	write(t, filepath.Join(proj, "Cargo.toml"), "[package]\nname=\"real\"\nversion=\"0.1.0\"\nedition=\"2021\"\n[workspace]\n", 0o644)
	write(t, filepath.Join(proj, "src", "lib.rs"), "pub fn words() -> Vec<String> { (0..100).map(|n| format!(\"word {n}\")).collect() }\n", 0o644)
	write(t, filepath.Join(proj, "src", "main.rs"), "fn main() { println!(\"{}\", real::words().len()); }\n", 0o644)
	target := filepath.Join(proj, "target")
	build := func() string {
		c := exec.Command(cargo, "build", "-j2", "--offline")
		c.Dir = proj
		// HOME stays real so rustup finds its toolchain; output stays in the fixture.
		c.Env = append(os.Environ(), "CARGO_TARGET_DIR="+target)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	if !strings.Contains(build(), "Compiling") {
		t.Fatal("first build compiled nothing")
	}
	cache := Cache{Path: target, Project: proj, Kind: "cargo-target", Proof: "test"}
	fresh := func(after string) {
		t.Helper()
		if out := build(); strings.Contains(out, "Compiling") {
			t.Fatalf("recompiled after %s: %s", after, out)
		}
		out, err := exec.Command(filepath.Join(target, "debug", "real")).Output()
		if err != nil || strings.TrimSpace(string(out)) != "100" {
			t.Fatalf("binary broken after %s: %s %v", after, out, err)
		}
	}
	r, err := env.Compress(ctx, cache, nil)
	if err != nil || r.Files == 0 || r.Failed >= r.Files { // some files do not get smaller
		t.Fatalf("%+v %v", r, err)
	}
	t.Logf("compressed %d files: %s to %s", r.Files, Bytes(r.Before), Bytes(r.After))
	fresh("compression")
	m, err := env.Archive(ctx, cache, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("archived %s into %s", Bytes(m.Bytes), Bytes(m.Packed))
	if err := env.Restore(ctx, target); err != nil {
		t.Fatal(err)
	}
	fresh("in-place archive and restore")
}
