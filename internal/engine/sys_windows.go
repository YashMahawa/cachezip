package engine

import (
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

type fileID struct{ dev, ino uint64 }

type fileStat struct {
	id         fileID
	nlink      uint64
	allocated  int64
	uid        int
	compressed bool
	changed    int64
}

var getCompressedSize = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCompressedFileSizeW")

func statFile(path string, info fs.FileInfo) fileStat {
	s := fileStat{nlink: 1, allocated: info.Size(), changed: info.ModTime().UnixNano()}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return s
	}
	var high uint32
	low, _, callErr := getCompressedSize.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&high)))
	if uint32(low) != 0xffffffff || callErr == windows.ERROR_SUCCESS {
		s.allocated = int64(high)<<32 | int64(uint32(low))
		s.compressed = s.allocated < info.Size()
	}
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return s
	}
	defer windows.CloseHandle(h)
	var bi windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &bi) == nil {
		s.nlink = uint64(bi.NumberOfLinks)
		s.id = fileID{uint64(bi.VolumeSerialNumber), uint64(bi.FileIndexHigh)<<32 | uint64(bi.FileIndexLow)}
	}
	return s
}

// Caches live in the user's profile; NTFS permissions stop edits to others' files.
func ownedByMe(fileStat) bool { return true }

func freeSpace(path string) (int64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var free uint64
	err = windows.GetDiskFreeSpaceEx(p, &free, nil, nil)
	return int64(free), err
}

func stateDir(home string) string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, "cachezip")
	}
	return filepath.Join(home, "AppData", "Local", "cachezip")
}

func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var ov windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov); err != nil {
		f.Close()
		return nil, errLocked
	}
	return func() { f.Close() }, nil
}

// Windows cannot flush a folder; NTFS journals names itself.
func syncDir(string) {}

// Symlink timestamps are not preserved on Windows.
func setLinkTime(string, int64) error { return nil }

// infoOf asks the file itself. What a folder listing says about times and sizes
// can be out of date on NTFS, which would look like a change while archiving.
func infoOf(path string, _ fs.DirEntry) (fs.FileInfo, error) { return os.Lstat(path) }
