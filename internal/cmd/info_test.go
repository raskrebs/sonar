package cmd

import (
	"strings"
	"testing"

	"github.com/raskrebs/sonar/internal/ports"
)

// TestInfoSaysWhereAProcessCameFrom: the working directory, parent, group and
// service a scan already knows are printed, so nobody has to `ps` for them.
func TestInfoSaysWhereAProcessCameFrom(t *testing.T) {
	out := captureStdout(t, func() {
		printPortInfo(&ports.ListeningPort{
			Port: 8000, PID: 4242, PPID: 4200, Process: "uvicorn",
			Command: "uv run uvicorn app:app", Cwd: "/srv/shop/api",
			Group: "shop", Tag: "api",
		})
	})
	for _, want := range []string{"Parent PID:", "4200", "Directory:", "/srv/shop/api", "Group:", "shop", "Service:", "api"} {
		if !strings.Contains(out, want) {
			t.Errorf("info output lacks %q:\n%s", want, out)
		}
	}
}
