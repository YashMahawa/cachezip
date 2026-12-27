package engine

import "os"

// Windows cannot flush a volume without administrator rights, so each file is
// flushed; NTFS journals the names.
func flushFile(f *os.File) error { return f.Sync() }

func commit(string) error { return nil }
