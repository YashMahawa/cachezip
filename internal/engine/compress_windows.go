package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"golang.org/x/sys/windows"
)

type ntfs struct{}

func platformInPlace(path string) bool {
	_, err := platformBackend(path) // NTFS
	return err == nil
}

func platformBackend(path string) (backend, error) {
	vol, err := windows.UTF16PtrFromString(filepath.VolumeName(path) + `\`)
	if err != nil {
		return nil, err
	}
	name := make([]uint16, 32)
	if err := windows.GetVolumeInformation(vol, nil, 0, nil, nil, nil, &name[0], uint32(len(name))); err != nil {
		return nil, err
	}
	if windows.UTF16ToString(name) != "NTFS" {
		return nil, errors.New("only NTFS supports compact; use archive mode")
	}
	return ntfs{}, nil
}

func (ntfs) Name() string  { return "NTFS compression" }
func (ntfs) Since() bool   { return false }
func (ntfs) InPlace() bool { return true }

// Compress tries the modern form first. Some drives do not offer it, and
// compact.exe then reports success all the same, so every file is looked at.
// What is left gets NTFS's own older compression.
func (ntfs) Compress(ctx context.Context, files []string) (int, error) {
	if _, err := compact(ctx, files, "/c", "/exe:xpress8k", "/i", "/q"); err != nil {
		return 0, err
	}
	left := still(files, false)
	if len(left) == 0 {
		return 0, nil
	}
	if _, err := compact(ctx, left, "/c", "/i", "/q"); err != nil {
		return 0, err
	}
	return len(still(left, false)), nil
}

// Expand turns files back into plain ones.
func (ntfs) Expand(ctx context.Context, files []string) (int, error) {
	if _, err := compact(ctx, files, "/u", "/exe:xpress8k", "/i", "/q"); err != nil {
		return 0, err
	}
	left := still(files, true)
	if len(left) == 0 {
		return 0, nil
	}
	if _, err := compact(ctx, left, "/u", "/i", "/q"); err != nil {
		return 0, err
	}
	return len(still(left, true)), nil
}

// still lists the files that are, or are not, compressed.
func still(files []string, compressed bool) []string {
	var out []string
	for _, f := range files {
		if info, err := os.Lstat(f); err == nil && statFile(f, info).compressed == compressed {
			out = append(out, f)
		}
	}
	return out
}

// compact passes small groups to stay under the command-line length limit.
func compact(ctx context.Context, files []string, flags ...string) (int, error) {
	failed := 0
	for start := 0; start < len(files); {
		args := slices.Clone(flags)
		n := 0
		for end := start; end < len(files) && n+len(files[end]) < 7000; end++ {
			n += len(files[end]) + 3
			args = append(args, files[end])
		}
		count := len(args) - len(flags)
		if count == 0 { // a single path too long for the batch
			count, args = 1, append(args, files[start])
		}
		if err := exec.CommandContext(ctx, "compact.exe", args...).Run(); err != nil {
			failed += count
		}
		start += count
		if ctx.Err() != nil {
			return failed, ctx.Err()
		}
	}
	return failed, nil
}
