//go:build !windows

package kernel

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func SyncDir(dir string) {
	d, err := os.Open(dir)
	Check(err)
	defer d.Close()
	Check(d.Sync())
}

func flockRetry(fd int, how int) error {
	for {
		err := unix.Flock(fd, how)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

func FileLock(path string, timeout time.Duration) func() {
	Check(os.MkdirAll(filepath.Dir(path), 0755))
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	Check(e)
	deadline := time.Now().Add(timeout)
	for {
		e = flockRetry(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if e == nil {
			break
		}
		if !errors.Is(e, unix.EWOULDBLOCK) || time.Now().After(deadline) {
			f.Close()
			Fail("LOCK_BUSY", "操作正在进行，请稍后重试", 503)
		}
		time.Sleep(25 * time.Millisecond)
	}
	return func() { _ = flockRetry(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }
}

func SharedFileLock(path string) func() {
	Check(os.MkdirAll(filepath.Dir(path), 0755))
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	Check(e)
	if err := flockRetry(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		_ = f.Close()
		Fail("LOCK_BUSY", "主控正在执行独占维护操作，请稍后重试", 503)
	}
	return func() { _ = flockRetry(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }
}

func TryExclusiveFileLock(path string) (func(), bool) {
	Check(os.MkdirAll(filepath.Dir(path), 0755))
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	Check(e)
	if err := flockRetry(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, false
	}
	return func() { _ = flockRetry(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, true
}

func AvailableDiskBytes(path string, directory bool) *uint64 {
	info, err := os.Stat(path)
	if err != nil || (directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		return nil
	}
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil || stat.Bsize <= 0 {
		return nil
	}
	blockSize, freeBlocks := uint64(stat.Bsize), uint64(stat.Bavail)
	if freeBlocks > math.MaxUint64/blockSize {
		return nil
	}
	free := freeBlocks * blockSize
	return &free
}

func FileInode(_ string, info os.FileInfo) uint64 {
	if info == nil {
		return 0
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}
