package share

import (
	"context"
	"errors"
)

// keepAwake holds the machine awake until the returned func is called, and
// says in one sentence what that hold does and does not cover.
//
// A share served from a laptop is only as alive as the laptop: walk away, it
// idles to sleep, and the person on the other end of the link gets a 502.
// `sonar share --caf` asks the daemon to hold the machine awake for exactly as
// long as the share is live — not the terminal, which is gone the moment the
// URL is printed.
//
// Each platform has its own file: caffeinate on macOS, systemd-inhibit on
// Linux, SetThreadExecutionState on Windows. Where none of them is available
// the error says why, and the share goes ahead with a warning rather than
// failing: the link still works for as long as the machine stays up.
type awakeFunc func(ctx context.Context) (release func(), note string, err error)

// errAwakeUnsupported is the answer on a platform with no way to hold sleep.
var errAwakeUnsupported = errors.New("--caf has no way to keep this kind of machine awake, so it may still sleep and take the share with it")

// holdAwake takes the hold for l if it does not have one, and returns the
// sentence to show the person either way. The hold is tied to the tunnel: it is
// released when the share ends however it ends.
func (m *Manager) holdAwake(ctx context.Context, l *live) string {
	l.mu.Lock()
	held := l.release != nil
	l.mu.Unlock()
	if held {
		return ""
	}
	release, note, err := m.keepAwake(ctx)
	if err != nil {
		return err.Error()
	}
	l.mu.Lock()
	l.release = release
	l.share.KeepAwake = true
	l.mu.Unlock()
	return note
}

// releaseAwake lets the machine sleep again. Safe to call when nothing is held.
func (l *live) releaseAwake() {
	l.mu.Lock()
	release := l.release
	l.release = nil
	l.share.KeepAwake = false
	l.mu.Unlock()
	if release != nil {
		release()
	}
}
