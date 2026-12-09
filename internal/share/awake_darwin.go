package share

import (
	"context"
	"fmt"
	"os"
	"strconv"
)

// keepAwake on macOS is caffeinate: -i stops idle sleep, -s stops system sleep
// on AC power, and -w ties it to the daemon so a daemon killed hard does not
// leave the Mac awake forever.
func keepAwake(ctx context.Context) (func(), string, error) {
	release, err := holdCommand(ctx, "caffeinate", "-i", "-s", "-w", strconv.Itoa(os.Getpid()))
	if err != nil {
		return nil, "", fmt.Errorf("%w, so this Mac may still sleep and take the share with it", err)
	}
	return release, "This Mac is kept awake while the share is live. Closing the lid on battery still puts it to sleep.", nil
}
