//go:build windows

package filelock

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// The lock is a single byte at offset 1<<62, past any byte a lock file will
// ever hold.
//
// LockFileEx makes the range it locks unreadable to every other process, so
// locking the whole file would hide what the file holds: the daemon's lock
// file publishes the holder's pid, and LockHolderPID and
// ErrAlreadyRunning.PID came back 0 while a daemon held a whole-file lock. A
// range that cannot overlap the contents keeps flock's semantics — the lock
// lives on the open handle and dies with it — and leaves offset 0 readable.
const (
	lockOffsetLow  = 0
	lockOffsetHigh = 1 << 30 // (1<<30)<<32 == byte 1<<62 of the file
	lockBytesLow   = 1
	lockBytesHigh  = 0
)

// lockRange is the region LockFileEx and UnlockFileEx both address. The offset
// travels in the OVERLAPPED, the length in the byte-count arguments.
func lockRange() *windows.Overlapped {
	return &windows.Overlapped{Offset: lockOffsetLow, OffsetHigh: lockOffsetHigh}
}

// Lock takes an exclusive lock on f, waiting for as long as another handle
// holds it. f must be opened for synchronous I/O, as os.OpenFile does.
func Lock(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK,
		0, lockBytesLow, lockBytesHigh, lockRange())
}

// TryLock takes an exclusive lock on f without waiting. It returns ErrLocked
// when another handle holds it.
func TryLock(f *os.File) error {
	err := windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, lockBytesLow, lockBytesHigh, lockRange())
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return ErrLocked
	}
	return err
}

// Unlock releases a lock taken with Lock or TryLock.
func Unlock(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0,
		lockBytesLow, lockBytesHigh, lockRange())
}
