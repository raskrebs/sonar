package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestTryLockRefusedWhileHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	a, b := open(t, path), open(t, path)
	if err := TryLock(a); err != nil {
		t.Fatalf("first TryLock: %v", err)
	}
	if err := TryLock(b); !errors.Is(err, ErrLocked) {
		t.Fatalf("second TryLock = %v, want ErrLocked", err)
	}
	if err := Unlock(a); err != nil {
		t.Fatal(err)
	}
	if err := TryLock(b); err != nil {
		t.Fatalf("TryLock after Unlock: %v", err)
	}
	_ = Unlock(b)
}

func TestTryLockWorksOnAReadOnlyHandle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	open(t, path) // create it
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := TryLock(f); err != nil {
		t.Fatalf("TryLock on a read-only handle: %v", err)
	}
	if err := TryLock(open(t, path)); !errors.Is(err, ErrLocked) {
		t.Fatalf("second TryLock = %v, want ErrLocked", err)
	}
	_ = Unlock(f)
}

func TestLockWaitsThenGivesUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	a, b := open(t, path), open(t, path)
	if err := TryLock(a); err != nil {
		t.Fatal(err)
	}
	if err := Lock(b, 50*time.Millisecond); !errors.Is(err, ErrLocked) {
		t.Fatalf("Lock while held = %v, want ErrLocked", err)
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = Unlock(a)
	}()
	if err := Lock(b, 5*time.Second); err != nil {
		t.Fatalf("Lock after the holder let go: %v", err)
	}
	_ = Unlock(b)
}
