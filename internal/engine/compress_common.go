package engine

import "os"

func allocatedNow(path string, fallback int64) int64 {
	info, err := os.Lstat(path)
	if err != nil {
		return fallback
	}
	return statFile(path, info).allocated
}
