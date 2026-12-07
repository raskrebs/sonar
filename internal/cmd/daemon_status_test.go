package cmd

import "testing"

// TestStatusDurationsReadLikeTheConfig: `sonar daemon status` prints a value
// the way config.yaml takes it, not as a millisecond count.
func TestStatusDurationsReadLikeTheConfig(t *testing.T) {
	for ms, want := range map[int64]string{
		2000: "2s", 250: "250ms", 12500: "12.5s", 86400000: "24h", 5400000: "1h30m", 90000: "1m30s", 1800000: "30m",
	} {
		if got := msDuration(ms); got != want {
			t.Errorf("msDuration(%d) = %q, want %q", ms, got, want)
		}
	}
}
