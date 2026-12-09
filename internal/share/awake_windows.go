package share

import (
	"context"
	"errors"
	"runtime"

	"golang.org/x/sys/windows"
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

var setThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

// keepAwake on Windows is SetThreadExecutionState. The state belongs to the
// thread that set it, so one goroutine pinned to its OS thread sets it, waits
// for the release, and clears it on that same thread.
func keepAwake(ctx context.Context) (func(), string, error) {
	if err := setThreadExecutionState.Find(); err != nil {
		return nil, "", errors.New("SetThreadExecutionState is not available, so this PC may still sleep and take the share with it")
	}
	ctx, cancel := context.WithCancel(ctx)
	held := make(chan bool, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		r, _, _ := setThreadExecutionState.Call(esContinuous | esSystemRequired)
		held <- r != 0
		if r == 0 {
			return
		}
		<-ctx.Done()
		setThreadExecutionState.Call(esContinuous)
	}()
	if !<-held {
		cancel()
		return nil, "", errors.New("Windows refused to hold sleep, so this PC may still sleep and take the share with it")
	}
	return cancel, "This PC is kept awake while the share is live. Closing a laptop lid may still put it to sleep.", nil
}
