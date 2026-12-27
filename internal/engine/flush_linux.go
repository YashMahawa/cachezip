package engine

import (
	"os"

	"golang.org/x/sys/unix"
)

func flushFile(*os.File) error { return nil } // commit covers it

// commit writes the whole filesystem holding dir to disk and reports failures.
func commit(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return unix.Syncfs(int(f.Fd()))
}
