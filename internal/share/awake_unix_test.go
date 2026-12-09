//go:build !windows

package share

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A lock command that dies at once did not get the lock, and what it said is
// the reason the person reads.
func TestAHoldThatExitsAtOnceIsAnErrorWithWhatItSaid(t *testing.T) {
	_, err := holdCommand(context.Background(), "sh", "-c", "echo 'Failed to inhibit: Access denied' >&2; exit 1")
	if err == nil || !strings.Contains(err.Error(), "Access denied") {
		t.Fatalf("err = %v, want the command's own reason", err)
	}
}

func TestAHoldCommandThatIsNotInstalledSaysSo(t *testing.T) {
	_, err := holdCommand(context.Background(), "sonar-no-such-inhibitor")
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("err = %v", err)
	}
}

// Releasing ends the wrapper and the child it holds the lock through, so
// nothing is left running.
func TestReleasingEndsTheWholeHold(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child")
	release, err := holdCommand(context.Background(), "sh", "-c", "sleep 60 & echo $! > "+pidFile+"; wait")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	child := strings.TrimSpace(string(raw))
	release()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if exec.Command("kill", "-0", child).Run() != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the held child %s is still running after release", child)
}
