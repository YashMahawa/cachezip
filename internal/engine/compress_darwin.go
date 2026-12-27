package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type apfs struct{ afsctool string }

func fsType(path string) (string, error) {
	var v unix.Statfs_t
	if err := unix.Statfs(path, &v); err != nil {
		return "", err
	}
	var name []byte
	for _, c := range v.Fstypename {
		if c == 0 {
			break
		}
		name = append(name, byte(c))
	}
	return string(name), nil
}

func platformInPlace(path string) bool {
	t, err := fsType(path)
	return err == nil && (t == "apfs" || t == "hfs")
}

func platformBackend(path string) (backend, error) {
	if t, err := fsType(path); err != nil {
		return nil, err
	} else if t != "apfs" && t != "hfs" {
		return nil, errors.New(t + " has no transparent compression; use archive mode")
	}
	a := apfs{}
	for _, p := range []string{"/opt/homebrew/bin/afsctool", "/usr/local/bin/afsctool"} {
		if _, err := os.Stat(p); err == nil {
			a.afsctool = p
			break
		}
	}
	return a, nil
}

func (a apfs) Name() string {
	if a.afsctool != "" {
		return "APFS LZFSE (afsctool)"
	}
	return "APFS (ditto)"
}
func (apfs) Since() bool { return false }

// afsctool rewrites the same inode; the ditto fallback swaps in a new file.
func (a apfs) InPlace() bool { return a.afsctool != "" }

func (a apfs) Compress(ctx context.Context, files []string) (int, error) {
	times := make([]time.Time, len(files))
	for i, f := range files {
		if info, err := os.Lstat(f); err == nil {
			times[i] = info.ModTime()
		}
	}
	if a.afsctool != "" {
		// Non-zero exit covers single unsuitable files; the flag below is the truth.
		_ = exec.CommandContext(ctx, a.afsctool, append([]string{"-c", "-T", "LZFSE", "-J2"}, files...)...).Run()
	} else {
		for _, f := range files {
			if err := ditto(ctx, f); err != nil && ctx.Err() != nil {
				break
			}
		}
	}
	failed := 0
	for i, f := range files {
		info, err := os.Lstat(f)
		if err != nil || !isCompressed(info.Sys().(*syscall.Stat_t)) {
			failed++
		}
		// afsctool keeps only microseconds; put the exact time back.
		if err == nil && !times[i].IsZero() && !info.ModTime().Equal(times[i]) {
			_ = os.Chtimes(f, times[i], times[i])
		}
	}
	return failed, ctx.Err()
}

// Expand turns files back into plain ones.
func (a apfs) Expand(ctx context.Context, files []string) (int, error) {
	failed := 0
	for _, f := range files {
		if ctx.Err() != nil {
			return failed, ctx.Err()
		}
		info, err := os.Lstat(f)
		if err != nil {
			continue // a build removed it
		}
		if a.afsctool != "" { // keeps the inode, and so hard links
			_ = exec.CommandContext(ctx, a.afsctool, "-d", f).Run()
			if now, err := os.Lstat(f); err == nil && !now.ModTime().Equal(info.ModTime()) && now.Size() == info.Size() {
				_ = os.Chtimes(f, info.ModTime(), info.ModTime())
			}
		} else if info.Sys().(*syscall.Stat_t).Nlink == 1 {
			_ = swap(ctx, f, false, "--nopreserveHFSCompression")
		}
		if now, err := os.Lstat(f); err == nil && isCompressed(now.Sys().(*syscall.Stat_t)) {
			failed++
		}
	}
	return failed, nil
}

func ditto(ctx context.Context, path string) error {
	return swap(ctx, path, true, "--hfsCompression")
}

// swap writes a copy with ditto, checks it, and puts it in place unless the
// original changed meanwhile.
func swap(ctx context.Context, path string, want bool, flag string) error {
	before, err := os.Lstat(path)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(path), ".cachezip-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "f")
	// --noclone: a plain ditto may clone and silently not compress.
	if err := exec.CommandContext(ctx, "/usr/bin/ditto", "--noclone", flag, path, tmp).Run(); err != nil {
		return err
	}
	info, err := os.Lstat(tmp)
	if err != nil || isCompressed(info.Sys().(*syscall.Stat_t)) != want {
		return errors.New("ditto did not do it")
	}
	a, err := hashFile(path)
	if err != nil {
		return err
	}
	b, err := hashFile(tmp)
	if err != nil || !bytes.Equal(a, b) {
		return errors.New("copy differs")
	}
	now, err := os.Lstat(path)
	if err != nil {
		return err
	}
	x, y := before.Sys().(*syscall.Stat_t), now.Sys().(*syscall.Stat_t)
	if x.Ino != y.Ino || x.Size != y.Size || x.Mtimespec != y.Mtimespec || x.Ctimespec != y.Ctimespec {
		return errors.New("the file changed meanwhile")
	}
	return os.Rename(tmp, path)
}

func hashFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return h.Sum(nil), err
}
