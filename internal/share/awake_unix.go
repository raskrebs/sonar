//go:build !windows

package share

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// holdCommand runs a command that holds a sleep lock for as long as it runs.
//
// It runs in its own process group and the whole group is killed on release,
// so a wrapper such as systemd-inhibit does not leave its child behind. A
// command that exits straight away did not get the lock — no logind, a polkit
// refusal over SSH — and that is returned as the error, with what it said.
func holdCommand(ctx context.Context, name string, args ...string) (func(), error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, fmt.Errorf("%s is not installed", name)
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("could not start %s: %w", name, err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	select {
	case err := <-exited:
		cancel()
		said := strings.TrimSpace(stderr.String())
		if said == "" && err != nil {
			said = err.Error()
		}
		if said == "" {
			said = "it exited straight away"
		}
		return nil, fmt.Errorf("%s did not hold: %s", name, said)
	case <-time.After(awakeSettle):
	}
	return cancel, nil
}

// awakeSettle is how long a hold command gets to fail before it counts as held.
var awakeSettle = 300 * time.Millisecond
