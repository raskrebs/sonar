// Package filelock is the advisory, cross-process file lock sonar uses in two
// places: the daemon's single-instance lock (non-blocking: a second daemon
// should give up, not wait) and the config store's read-modify-write lock
// (blocking: a second writer should wait its turn).
//
// The lock belongs to the open file handle — flock on Unix, LockFileEx on
// Windows — so it is released when the handle is closed or its process dies,
// and two handles in the same process exclude each other just as two
// processes do. It is advisory: it only keeps out code that also takes it.
package filelock

import "errors"

// ErrLocked is what TryLock returns when another handle holds the lock.
var ErrLocked = errors.New("lock held by another process")
