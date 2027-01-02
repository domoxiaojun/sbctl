package kernel

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFaultAndAttemptBoundaries(t *testing.T) {
	t.Parallel()
	err := Attempt(func() {
		Fail("BAD_INPUT", "bad input", 422)
	})
	var f *Fault
	if !errors.As(err, &f) || f.Code != "BAD_INPUT" || f.Status != 422 {
		t.Fatalf("unexpected fault: %v", err)
	}

	// Runtime panic must NOT be swallowed as a domain error
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected runtime panic to propagate")
		}
	}()
	_ = Attempt(func() {
		var s []int
		_ = s[1]
	})
}

func TestDecodeStrictAndDecimalBytes(t *testing.T) {
	t.Parallel()
	type payload struct {
		Name  string       `json:"name"`
		Bytes DecimalBytes `json:"bytes"`
	}
	got := DecodeStrict[payload]([]byte(`{"name":"n1","bytes":"1048576"}`))
	if got.Name != "n1" || got.Bytes != 1048576 {
		t.Fatalf("unexpected decoded value: %+v", got)
	}
	if string(Canonical(got)) != `{"name":"n1","bytes":"1048576"}` {
		t.Fatalf("unexpected canonical json: %s", Canonical(got))
	}

	// Reject case-insensitive duplicate keys
	err := Attempt(func() {
		_ = DecodeStrict[payload]([]byte(`{"name":"n1","Name":"n2","bytes":"1"}`))
	})
	if PublicFault(err).Code != "INVALID_JSON" {
		t.Fatalf("expected INVALID_JSON on duplicate key, got %v", err)
	}
}

func TestCrossPlatformLocksDiskAndInode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "test.lock")

	unlock := FileLock(lockPath, 50*time.Millisecond)
	if _, ok := TryExclusiveFileLock(lockPath); ok {
		t.Fatal("expected exclusive lock contention")
	}
	unlock()

	unlockShared := SharedFileLock(lockPath)
	if _, ok := TryExclusiveFileLock(lockPath); ok {
		t.Fatal("expected shared lock to block exclusive lock")
	}
	unlockShared()

	dataFile := filepath.Join(dir, "a.json")
	AtomicWrite(dataFile, []byte(`{"ok":true}`), 0600)
	info1, err := os.Stat(dataFile)
	if err != nil {
		t.Fatal(err)
	}
	ino1 := FileInode(dataFile, info1)

	AtomicWrite(dataFile, []byte(`{"ok":false}`), 0600)
	info2, err := os.Stat(dataFile)
	if err != nil {
		t.Fatal(err)
	}
	ino2 := FileInode(dataFile, info2)
	if ino1 != 0 && ino2 != 0 && ino1 == ino2 {
		t.Fatalf("expected atomic rename to replace file inode, got %d == %d", ino1, ino2)
	}

	if free := AvailableDiskBytes(dir, true); free == nil || *free == 0 {
		t.Fatalf("expected non-zero available disk bytes, got %v", free)
	}
}
