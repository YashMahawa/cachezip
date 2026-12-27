package engine

import (
	"os"

	"golang.org/x/sys/unix"
)

// A plain fsync hands the file to the drive; commit then flushes the drive's
// cache once (Go's Sync is F_FULLFSYNC on macOS).
func flushFile(f *os.File) error { return unix.Fsync(int(f.Fd())) }

func commit(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
