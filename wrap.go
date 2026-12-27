package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/YashMahawa/cachezip/internal/engine"
)

// wrap restores archived caches the command needs, then runs it.
func wrap(ctx context.Context, env engine.Env, args []string, execute bool) error {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return errUsage
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := env.Recover(); err != nil {
		return err
	}
	if _, err := env.MountAll(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "cachezip:", err)
	}
	for _, path := range env.Needed(dir, args, os.Getenv("CARGO_TARGET_DIR")) {
		fmt.Fprintln(os.Stderr, "cachezip: restoring", path)
		if err := env.RestoreAndMark(ctx, path); err != nil {
			return fmt.Errorf("could not restore %s: %w", path, err)
		}
	}
	if !execute {
		return nil
	}
	c := exec.Command(args[0], args[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}

var hooked = []string{"cargo", "npm", "pnpm", "yarn", "bun", "gradle", "go", "xcodebuild", "python", "pytest"}

func hook(shell string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, t := range hooked {
		switch shell {
		case "bash", "zsh":
			fmt.Fprintf(&b, "%s() { '%s' run -- %s \"$@\"; }\n", t, strings.ReplaceAll(exe, "'", `'\''`), t)
		case "fish":
			fmt.Fprintf(&b, "function %s; '%s' run -- %s $argv; end\n", t, strings.ReplaceAll(exe, "'", `\'`), t)
		case "powershell":
			// The real tool is resolved by exec inside "run", so the function does not recurse.
			fmt.Fprintf(&b, "function %s { & '%s' run -- %s @args }\n", t, strings.ReplaceAll(exe, "'", "''"), t)
		default:
			return "", errUsage
		}
	}
	return b.String(), nil
}
