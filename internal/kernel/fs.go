package kernel

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

func FileURIPath(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

func Read(path string) []byte { return ReadLimited(path, MaxDocument) }

func ReadLimited(path string, limit int) []byte {
	f, e := os.Open(path)
	Check(e)
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	Check(e)
	if len(b) > limit {
		Fail("INPUT_TOO_LARGE", "文件超过大小限制", 413)
	}
	return b
}

func AtomicWriteNoDirSync(path string, data []byte, mode os.FileMode) {
	dir := filepath.Dir(path)
	Check(os.MkdirAll(dir, 0755))
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".")
	Check(err)
	tmpName := f.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()
	defer f.Close()
	_, err = f.Write(data)
	Check(err)
	Check(f.Chmod(mode))
	Check(f.Sync())
	Check(f.Close())
	Check(os.Rename(tmpName, path))
	renamed = true
}

func AtomicWrite(path string, data []byte, mode os.FileMode) {
	AtomicWriteNoDirSync(path, data, mode)
	SyncDir(filepath.Dir(path))
}

func Exists(path string) bool {
	_, e := os.Stat(path)
	if e != nil && !os.IsNotExist(e) {
		Check(e)
	}
	return e == nil
}
