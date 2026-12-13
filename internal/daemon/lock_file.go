package daemon

import (
	"os"

	"github.com/raskrebs/sonar/internal/filelock"
)

// errLockBusy marks the "another process holds it" case so AcquireLock can
// turn it into ErrAlreadyRunning.
var errLockBusy = filelock.ErrLocked

// The daemon lock never waits: a second `sonar serve` reports the running one
// and exits. The OS-specific locking lives in internal/filelock, shared with
// the config store (see filelock_windows.go for why Windows locks one byte
// far past the end of the file).
func lockFile(f *os.File) error   { return filelock.TryLock(f) }
func unlockFile(f *os.File) error { return filelock.Unlock(f) }
