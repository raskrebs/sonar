package cmd

import (
	"slices"
	"testing"
)

// TestDirectLogsShowTheLinesAskedFor: without a daemon, `sonar logs -n 50`
// used to show tail's default ten lines, and a container's whole history.
func TestDirectLogsShowTheLinesAskedFor(t *testing.T) {
	if got, want := tailArgs([]string{"/tmp/a.log"}, 50, false), []string{"tail", "-n", "50", "/tmp/a.log"}; !slices.Equal(got, want) {
		t.Errorf("tailArgs = %v, want %v", got, want)
	}
	if got, want := dockerLogsArgs("db", 50, true), []string{"logs", "--tail", "50", "-f", "db"}; !slices.Equal(got, want) {
		t.Errorf("dockerLogsArgs = %v, want %v", got, want)
	}
}
