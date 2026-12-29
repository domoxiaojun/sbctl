package sbctl

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

func read(path string) []byte { return readLimited(path, MaxDocument) }

func readLimited(path string, limit int) []byte {
	f, e := os.Open(path)
	check(e)
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	check(e)
	if len(b) > limit {
		fail("INPUT_TOO_LARGE", "文件超过大小限制", 413)
	}
	return b
}
func atomicWriteNoDirSync(path string, data []byte, mode os.FileMode) {
	dir := filepath.Dir(path)
	check(os.MkdirAll(dir, 0755))
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".")
	check(err)
	defer os.Remove(f.Name())
	defer f.Close()
	check(f.Chmod(mode))
	_, err = f.Write(data)
	check(err)
	check(f.Sync())
	check(f.Close())
	check(os.Rename(f.Name(), path))
}
func syncDir(dir string) {
	d, err := os.Open(dir)
	check(err)
	defer d.Close()
	check(d.Sync())
}
func atomicWrite(path string, data []byte, mode os.FileMode) {
	atomicWriteNoDirSync(path, data, mode)
	syncDir(filepath.Dir(path))
}
func fileLock(path string, timeout time.Duration) func() {
	check(os.MkdirAll(filepath.Dir(path), 0755))
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	check(e)
	deadline := time.Now().Add(timeout)
	for {
		e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if e == nil {
			break
		}
		if !errors.Is(e, unix.EWOULDBLOCK) || time.Now().After(deadline) {
			f.Close()
			fail("LOCK_BUSY", "操作正在进行，请稍后重试", 503)
		}
		time.Sleep(25 * time.Millisecond)
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }
}
func exists(path string) bool {
	_, e := os.Stat(path)
	if e != nil && !os.IsNotExist(e) {
		check(e)
	}
	return e == nil
}
