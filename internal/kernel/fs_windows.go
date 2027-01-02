//go:build windows

package kernel

import (
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

func SyncDir(_ string) {}

func FileLock(path string, timeout time.Duration) func() {
	Check(os.MkdirAll(filepath.Dir(path), 0755))
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	Check(e)
	deadline := time.Now().Add(timeout)
	for {
		var ol windows.Overlapped
		err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			Fail("LOCK_BUSY", "操作正在进行，请稍后重试", 503)
		}
		time.Sleep(25 * time.Millisecond)
	}
	return func() {
		var ol windows.Overlapped
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
		_ = f.Close()
	}
}

func SharedFileLock(path string) func() {
	Check(os.MkdirAll(filepath.Dir(path), 0755))
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	Check(e)
	var ol windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol); err != nil {
		_ = f.Close()
		Fail("LOCK_BUSY", "主控正在执行独占维护操作，请稍后重试", 503)
	}
	return func() {
		var uol windows.Overlapped
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uol)
		_ = f.Close()
	}
}

func TryExclusiveFileLock(path string) (func(), bool) {
	Check(os.MkdirAll(filepath.Dir(path), 0755))
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	Check(e)
	var ol windows.Overlapped
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol); err != nil {
		_ = f.Close()
		return nil, false
	}
	return func() {
		var uol windows.Overlapped
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &uol)
		_ = f.Close()
	}, true
}

func AvailableDiskBytes(path string, directory bool) *uint64 {
	info, err := os.Stat(path)
	if err != nil || (directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		return nil
	}
	target := path
	if !directory {
		target = filepath.Dir(path)
	}
	p, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return nil
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, nil, nil); err != nil {
		return nil
	}
	return &free
}

func FileInode(path string, _ os.FileInfo) uint64 {
	if path == "" {
		return 0
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	h, err := windows.CreateFile(
		p,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		return 0
	}
	return (uint64(fi.FileIndexHigh) << 32) | uint64(fi.FileIndexLow)
}
