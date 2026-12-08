package cmd

import (
	"strings"
	"testing"
	"time"
)

// TestWaitRefusesANonPositiveTimeoutOrInterval: a zero --interval used to
// panic in the direct path, and a negative or sub-millisecond --timeout
// reached the daemon as one it refuses.
func TestWaitRefusesANonPositiveTimeoutOrInterval(t *testing.T) {
	timeout, interval := waitTimeoutFlag, waitIntervalFlag
	t.Cleanup(func() { waitTimeoutFlag, waitIntervalFlag = timeout, interval })

	for _, tc := range []struct {
		timeout, interval time.Duration
		want              string
	}{
		{-5 * time.Second, time.Second, "--timeout"},
		{time.Second, 0, "--interval"},
		{500 * time.Microsecond, time.Second, "--timeout"},
		{time.Second, 500 * time.Microsecond, "--interval"},
	} {
		waitTimeoutFlag, waitIntervalFlag = tc.timeout, tc.interval
		err := waitCmd.RunE(waitCmd, []string{"1"})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("timeout %s interval %s: err = %v, want %s refused", tc.timeout, tc.interval, err, tc.want)
		}
	}
}

// TestWatchRefusesAZeroInterval, which panicked on the direct path.
func TestWatchRefusesAZeroInterval(t *testing.T) {
	was := intervalFlag
	t.Cleanup(func() { intervalFlag = was })
	intervalFlag = 0
	if err := watchCmd.RunE(watchCmd, nil); err == nil || !strings.Contains(err.Error(), "--interval") {
		t.Errorf("err = %v, want --interval refused", err)
	}
}
