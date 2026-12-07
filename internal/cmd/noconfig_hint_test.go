package cmd

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// TestNoConfigHintFitsTheCommand: outside any project, each command points at
// its own way forward rather than at `sonar start`'s.
func TestNoConfigHintFitsTheCommand(t *testing.T) {
	chdir(t, t.TempDir())
	for _, tc := range []struct {
		name string
		run  func(*cobra.Command, []string) error
		want string
	}{
		{"down", downRun, "`sonar down <group>`"},
		{"env", envRun, "`sonar init` writes one"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run(&cobra.Command{}, nil)
			if err == nil {
				t.Fatal("no error outside a project")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want the hint %s", err, tc.want)
			}
			if strings.Contains(err.Error(), "sonar start --") {
				t.Errorf("error = %q suggests starting a command", err)
			}
		})
	}
}
