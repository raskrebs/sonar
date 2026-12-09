package share

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
)

// keepAwake holds the machine awake until the returned func is called.
//
// A share served from a laptop is only as alive as the laptop: walk away, the
// Mac idles to sleep, and the person on the other end of the link gets a 502.
// `sonar share --caf` asks the daemon to hold the machine awake for exactly as
// long as the share is live — not the terminal, which is gone the moment the
// URL is printed.
//
// On macOS this is caffeinate: -i stops idle sleep, -s stops system sleep on
// AC power, and -w ties it to the daemon so a daemon killed hard does not
// leave the Mac awake forever. Closing the lid on battery still sleeps; nothing
// short of a kernel extension stops that, and the note says so.
func keepAwake(ctx context.Context) (func(), error) {
	if runtime.GOOS != "darwin" {
		return nil, errors.New("--caf keeps a Mac awake; on this machine the share stops if it sleeps")
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, "caffeinate", "-i", "-s", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, errors.New("could not start caffeinate, so this Mac may still sleep: " + err.Error())
	}
	go func() { _ = cmd.Wait() }()
	return cancel, nil
}

const awakeNote = "This Mac is kept awake while the share is live. Closing the lid on battery still puts it to sleep."
