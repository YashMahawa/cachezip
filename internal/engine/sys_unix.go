//go:build unix

package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

type fileID struct{ dev, ino uint64 }

type fileStat struct {
	id         fileID
	nlink      uint64
	allocated  int64
	uid        int
	compressed bool
	changed    int64 // ctime, unix nanoseconds
}

func statFile(path string, info fs.FileInfo) fileStat {
	st := info.Sys().(*syscall.Stat_t)
	return fileStat{
		id:         fileID{uint64(st.Dev), uint64(st.Ino)},
		nlink:      uint64(st.Nlink),
		allocated:  int64(st.Blocks) * 512,
		uid:        int(st.Uid),
		compressed: isCompressed(st),
		changed:    ctimeOf(st),
	}
}

func ownedByMe(s fileStat) bool { return s.uid == os.Getuid() }

func freeSpace(path string) (int64, error) {
	var v unix.Statfs_t
	if err := unix.Statfs(path, &v); err != nil {
		return 0, err
	}
	return int64(v.Bavail) * int64(v.Bsize), nil
}

func stateDir(home string) string {
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "cachezip")
	}
	return filepath.Join(home, ".local", "state", "cachezip")
}

func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, errLocked
	}
	return func() { f.Close() }, nil
}

// syncDir makes names in a folder durable.
func syncDir(path string) {
	if f, err := os.Open(path); err == nil {
		f.Sync()
		f.Close()
	}
}

func setLinkTime(path string, mtime int64) error {
	t := unix.NsecToTimespec(mtime)
	return unix.UtimesNanoAt(unix.AT_FDCWD, path, []unix.Timespec{t, t}, unix.AT_SYMLINK_NOFOLLOW)
}

func infoOf(_ string, d fs.DirEntry) (fs.FileInfo, error) { return d.Info() }
