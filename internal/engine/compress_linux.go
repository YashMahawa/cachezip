package engine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"golang.org/x/sys/unix"
)

type btrfs struct{ bin string }

func platformInPlace(path string) bool {
	var v unix.Statfs_t
	return unix.Statfs(path, &v) == nil && int64(v.Type) == int64(unix.BTRFS_SUPER_MAGIC)
}

func platformBackend(path string) (backend, error) {
	var v unix.Statfs_t
	if err := unix.Statfs(path, &v); err != nil {
		return nil, err
	}
	if int64(v.Type) != int64(unix.BTRFS_SUPER_MAGIC) {
		if err := liveReady(); err != nil {
			return nil, err
		}
		return mountBackend{}, nil
	}
	bin, err := exec.LookPath("btrfs")
	if err != nil {
		return nil, errors.New("install btrfs-progs to compress on Btrfs")
	}
	return btrfs{bin}, nil
}

func (btrfs) Name() string  { return "Btrfs zstd" }
func (btrfs) Since() bool   { return true }
func (btrfs) InPlace() bool { return true }

// Defragmenting unshares extents held by snapshots or reflinks.
func (b btrfs) Compress(ctx context.Context, files []string) (int, error) {
	args := append([]string{"filesystem", "defragment", "-czstd", "--"}, files...)
	if out, err := exec.CommandContext(ctx, b.bin, args...).CombinedOutput(); err != nil {
		return 0, fmt.Errorf("btrfs: %w: %s", err, out)
	}
	return 0, nil
}
