package share

import (
	"context"
	"fmt"
	"os"
	"strconv"
)

// keepAwake on Linux is a logind inhibitor lock, taken through systemd-inhibit.
// The lock lasts as long as its child, a `tail --pid` on the daemon: the
// release kills it, and a daemon killed hard ends it too, the way -w does for
// caffeinate. Machines without systemd — containers, Alpine, WSL without it —
// get the error and a warning.
func keepAwake(ctx context.Context) (func(), string, error) {
	release, err := holdCommand(ctx, "systemd-inhibit",
		"--what=idle:sleep", "--who=sonar", "--why=Sharing a service with sonar share", "--mode=block",
		"tail", "--pid="+strconv.Itoa(os.Getpid()), "-f", "/dev/null")
	if err != nil {
		return nil, "", fmt.Errorf("%w, so this machine may still sleep and take the share with it", err)
	}
	return release, "This machine is kept awake while the share is live. Closing a laptop lid may still suspend it.", nil
}
