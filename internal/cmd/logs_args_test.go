package cmd

import (
	"slices"
	"testing"
)

// TestDirectLogsShowTheLinesAskedFor: without a daemon, `sonar logs -n 50`
// used to show tail's default ten lines, and a container's whole history.
func TestDirectLogsShowTheLinesAskedFor(t *testing.T) {
	lines, follow := logsLinesFlag, logsFollow
	t.Cleanup(func() { logsLinesFlag, logsFollow = lines, follow })
	logsLinesFlag, logsFollow = 50, false

	if got, want := tailArgs([]string{"/tmp/a.log"}), []string{"tail", "-n", "50", "/tmp/a.log"}; !slices.Equal(got, want) {
		t.Errorf("tailArgs = %v, want %v", got, want)
	}
	logsFollow = true
	if got, want := dockerLogsArgs("db"), []string{"logs", "--tail", "50", "-f", "db"}; !slices.Equal(got, want) {
		t.Errorf("dockerLogsArgs = %v, want %v", got, want)
	}
}
