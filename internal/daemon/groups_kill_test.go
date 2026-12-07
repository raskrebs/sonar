package daemon

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/raskrebs/sonar/internal/daemon/rpc"
	"github.com/raskrebs/sonar/internal/groups"
	"github.com/raskrebs/sonar/internal/scanner"
	"github.com/raskrebs/sonar/internal/state"
)

// exitingRuns is a run registry whose one run exits by itself while
// `groups.kill` is under way, the way a foreground `docker compose up` does
// once `docker stop` has taken its container down. Its process is already
// gone; the registry lists it for the first listed reads (the window between
// the reaper's wait and the record leaving the registry) and not after. It
// records what was marked stopping.
type exitingRuns struct {
	group    string
	pid      int
	listed   int
	reads    int
	stopping []int
}

func (f *exitingRuns) Run(state.Port) (state.Run, bool) { return state.Run{}, false }
func (f *exitingRuns) Prune()                           {}
func (f *exitingRuns) Stopping(pids []int)              { f.stopping = append(f.stopping, pids...) }
func (f *exitingRuns) ServicePIDs(group, _ string) []int {
	return f.GroupPIDs(group)
}
func (f *exitingRuns) GroupPIDs(group string) []int {
	f.reads++
	if group != f.group || f.reads > f.listed {
		return nil
	}
	return []int{f.pid}
}

// deadPID is the pid of a process that has exited and been reaped.
func deadPID(t *testing.T) int {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a unix process table")
	}
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("running true: %v", err)
	}
	return cmd.Process.Pid
}

// downFixture is a checkout whose sonar.yaml has one service and nothing
// listening, with the given run registry installed.
func downFixture(t *testing.T, ctx context.Context, runs RunRegistry) (*testClient, string) {
	t.Helper()
	h := newHarness(t, ctx)
	h.srv.runtime.SetRuns(runs)
	c := h.dial(ctx)
	parent := resolvedDir(t, t.TempDir())
	dir := mainCheckout(t, parent, "demo", "name: demo\nservices:\n  - name: db\n    cmd: docker compose up db\n    port: 4331\n")
	path := filepath.Join(dir, groups.ConfigName)
	if err := h.loop.LoadConfig(path); err != nil {
		t.Fatalf("indexing %s: %v", path, err)
	}
	if _, err := h.loop.Snapshot(scanner.Include{}); err != nil {
		t.Fatalf("priming: %v", err)
	}
	return c, path
}

// TestDownCountsARunThatExitedMidKillAsStopped is `sonar down` on a project
// whose run is gone by the time the killer reaches it, but still listed by
// the registry. That is the goal state: the row is a success, so `sonar down`
// exits 0 instead of reporting "no process with PID".
func TestDownCountsARunThatExitedMidKillAsStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runs := &exitingRuns{group: "demo", pid: deadPID(t), listed: 2}
	c, path := downFixture(t, ctx, runs)

	var env rpc.KillEnvelope
	if e := c.call("groups.kill", rpc.GroupsKillParams{ConfigPath: &path, Release: true}, &env); e != nil {
		t.Fatalf("groups.kill: %v", e)
	}
	if len(env.Results) != 1 {
		t.Fatalf("results = %+v, want one row for the run", env.Results)
	}
	if r := env.Results[0]; !r.OK || r.PID != runs.pid || r.Method != state.MethodNone {
		t.Fatalf("row %+v; a run already gone is stopped, with nothing signalled", r)
	}
}

// TestDownMarksEveryRunStoppingBeforeKilling: a run that exits by itself
// while the ports go down (and so has left the registry by the time the
// port-less runs are read again) was still stopped by `sonar down`. It has to
// be marked before anything is killed, or its exit is recorded as exited.
func TestDownMarksEveryRunStoppingBeforeKilling(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runs := &exitingRuns{group: "demo", pid: deadPID(t), listed: 1}
	c, path := downFixture(t, ctx, runs)

	var env rpc.KillEnvelope
	if e := c.call("groups.kill", rpc.GroupsKillParams{ConfigPath: &path, Release: true}, &env); e != nil {
		t.Fatalf("groups.kill: %v", e)
	}
	marked := false
	for _, pid := range runs.stopping {
		if pid == runs.pid {
			marked = true
		}
	}
	if !marked {
		t.Fatalf("stopping = %v, want the run %d marked so its exit reads stopped", runs.stopping, runs.pid)
	}
}
