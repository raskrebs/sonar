// Package filelock is the advisory, cross-process file lock behind the
// daemon's single-instance lock and the config store's write lock.
//
// The lock belongs to the open file handle — flock on Unix, LockFileEx on
// Windows — so it is released when the handle is closed or its process dies,
// and two handles in the same process exclude each other just as two
// processes do. It is advisory: it only keeps out code that also takes it.
// Waiting is always bounded, so a stopped or stuck holder cannot hang anyone.
package filelock

import (
	"errors"
	"os"
	"time"
)

// ErrLocked is what TryLock returns when another handle holds the lock, and
// what Lock returns when that is still so at its deadline.
var ErrLocked = errors.New("lock held by another process")

// ErrUnsupported wraps the error returned when the filesystem cannot lock at
// all (an NFS mount without a lock daemon, some FUSE filesystems). Callers
// that only want the lock as a safeguard can carry on without it.
var ErrUnsupported = errors.New("file locking is not supported here")

// pollInterval is how often Lock retries while it waits.
const pollInterval = 5 * time.Millisecond

// Lock takes an exclusive lock on f, retrying for up to timeout while another
// handle holds it. It returns ErrLocked if the lock is still held then.
func Lock(f *os.File, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := TryLock(f)
		if !errors.Is(err, ErrLocked) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(pollInterval)
	}
}
