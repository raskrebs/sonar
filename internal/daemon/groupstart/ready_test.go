package groupstart

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/raskrebs/sonar/internal/daemon/rpc"
	"github.com/raskrebs/sonar/internal/ports"
	"github.com/raskrebs/sonar/internal/scanner"
)

// foreignScan reports a listener on port that belongs to a process working in
// another project's directory, with its own pid and process name, next to the
// ports the group itself opens (attributed to dir).
func foreignScan(dir string, own []int, otherDir string, port, pid int, process string) func(scanner.Include) ([]ports.ListeningPort, error) {
	ownScan := probeScan(dir, own)
	return func(inc scanner.Include) ([]ports.ListeningPort, error) {
		out, _ := ownScan(inc)
		if dialable(port) {
			out = append(out, ports.ListeningPort{
				Port: port, BindAddress: "127.0.0.1", IPVersion: "ipv4",
				PID: pid, Process: process, Cwd: otherDir,
			})
		}
		return out, nil
	}
}

// TestRefusesAPortHeldByAnotherGroup: a declared port that something from
// another project already listens on is not "started" — the service is
// reported as failed, with who holds the port and what to do about it, and
// nothing is spawned into a port it cannot have.
func TestRefusesAPortHeldByAnotherGroup(t *testing.T) {
	skipOnWindows(t)
	dir := isolate(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	taken := ln.Addr().(*net.TCPAddr).Port

	other := filepath.Join(filepath.Dir(dir), "elsewhere")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, other, "name: elsewhere\nservices:\n  - name: squat\n    cmd: squat\n")

	apiPort := freePort(t)
	cmd := serviceCmd(t)
	path := writeConfig(t, dir, fmt.Sprintf(`name: itest
services:
  - name: web
    cmd: %s
    port: %d
  - name: api
    cmd: %s
    port: %d
    depends_on: [web]
`, cmd, taken, cmd, apiPort))

	c := startDaemonWith(t, ctx, foreignScan(dir, []int{apiPort}, other, taken, 4242, "squatter"))

	var start rpc.GroupsStartResult
	s, err := c.Stream(ctx, "groups.start", rpc.GroupsStartParams{ConfigPath: &path}, &start)
	if err != nil {
		t.Fatalf("groups.start: %v", err)
	}
	defer s.Close()

	chunks, end := collect(t, s)
	t.Cleanup(func() { killPIDs(chunks) })
	if len(chunks) != 2 {
		t.Fatalf("chunks = %+v, want one per service", chunks)
	}
	web := chunks[0]
	if web.Service != "web" || web.Error == "" || web.Skipped || web.PID != 0 {
		t.Fatalf("web chunk = %+v, want a refusal with nothing spawned", web)
	}
	for _, want := range []string{strconv.Itoa(taken), "squatter", "4242", "elsewhere", "sonar kill " + strconv.Itoa(taken)} {
		if !strings.Contains(web.Error, want) {
			t.Errorf("error %q should mention %q", web.Error, want)
		}
	}
	if api := chunks[1]; api.Service != "api" || !strings.Contains(api.Error, "web") {
		t.Errorf("api chunk = %+v, want it refused because web did not start", api)
	}
	if len(end.Started) != 0 || len(end.Errors) != 2 {
		t.Fatalf("end = %+v, want both reported as errors", end)
	}
}

// TestARerunIsStillANoOp: running the same group twice skips what the first
// run started, and is not mistaken for a port held by somebody else.
func TestARerunIsStillANoOp(t *testing.T) {
	skipOnWindows(t)
	dir := isolate(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	port := freePort(t)
	path := writeConfig(t, dir, fmt.Sprintf("name: itest\nservices:\n  - name: web\n    cmd: %s\n    port: %d\n",
		serviceCmd(t), port))
	c := startDaemon(t, ctx, dir, []int{port})

	for i, wantSkip := range []bool{false, true} {
		var start rpc.GroupsStartResult
		s, err := c.Stream(ctx, "groups.start", rpc.GroupsStartParams{ConfigPath: &path}, &start)
		if err != nil {
			t.Fatalf("groups.start #%d: %v", i+1, err)
		}
		chunks, end := collect(t, s)
		s.Close()
		t.Cleanup(func() { killPIDs(chunks) })
		if len(end.Errors) != 0 || len(chunks) != 1 || chunks[0].Skipped != wantSkip {
			dumpLogs(t, chunks)
			t.Fatalf("run #%d: chunks = %+v, end = %+v", i+1, chunks, end)
		}
	}
}

// TestWaitsForTheServiceItselfToListen: a service is reported started only
// once its own port answers, so the URL printed next to the tick works the
// moment it is printed — even for the last service, which nothing waits for.
func TestWaitsForTheServiceItselfToListen(t *testing.T) {
	skipOnWindows(t)
	dir := isolate(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	port := freePort(t)
	path := writeConfig(t, dir, fmt.Sprintf(`name: itest
services:
  - name: web
    cmd: %s
    port: %d
    env:
      SONAR_TEST_LISTEN_DELAY: 400ms
`, serviceCmd(t), port))
	c := startDaemon(t, ctx, dir, []int{port})

	var start rpc.GroupsStartResult
	s, err := c.Stream(ctx, "groups.start", rpc.GroupsStartParams{ConfigPath: &path}, &start)
	if err != nil {
		t.Fatalf("groups.start: %v", err)
	}
	defer s.Close()

	chunks, end := collect(t, s)
	t.Cleanup(func() { killPIDs(chunks) })
	if len(end.Started) != 1 || len(chunks) != 1 || chunks[0].Error != "" {
		dumpLogs(t, chunks)
		t.Fatalf("chunks = %+v, end = %+v", chunks, end)
	}
	if !dialable(port) {
		t.Fatalf("web was reported started but nothing answers on %d yet", port)
	}
}

// TestAServiceThatDiesBeforeListeningFails: a service that exits with an
// error before it opens its port is a failure, reported at once with its exit
// code and the last thing it logged — not a tick, and not a thirty-second wait.
func TestAServiceThatDiesBeforeListeningFails(t *testing.T) {
	skipOnWindows(t)
	dir := isolate(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	port := freePort(t)
	path := writeConfig(t, dir, fmt.Sprintf(`name: itest
services:
  - name: web
    cmd: sh -c 'echo address already in use; exit 3'
    port: %d
`, port))
	c := startDaemon(t, ctx, dir, []int{port})

	var start rpc.GroupsStartResult
	s, err := c.Stream(ctx, "groups.start", rpc.GroupsStartParams{ConfigPath: &path}, &start)
	if err != nil {
		t.Fatalf("groups.start: %v", err)
	}
	defer s.Close()

	chunks, end := collect(t, s)
	if len(chunks) != 1 || chunks[0].Error == "" || len(end.Errors) != 1 {
		t.Fatalf("chunks = %+v, end = %+v, want web reported as failed", chunks, end)
	}
	for _, want := range []string{"exit", "3", strconv.Itoa(port), "address already in use"} {
		if !strings.Contains(chunks[0].Error, want) {
			t.Errorf("error %q should mention %q", chunks[0].Error, want)
		}
	}
}

// TestAServiceThatNeverListensTimesOut: a service that stays up but never
// opens its port is reported as failed after the timeout, and left running
// for its log to be read; its pid and log come with the error.
func TestAServiceThatNeverListensTimesOut(t *testing.T) {
	skipOnWindows(t)
	dir := isolate(t)

	old := dependencyTimeout
	dependencyTimeout = 600 * time.Millisecond
	t.Cleanup(func() { dependencyTimeout = old })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	port := freePort(t)
	path := writeConfig(t, dir, fmt.Sprintf(`name: itest
services:
  - name: web
    cmd: sleep 30
    port: %d
`, port))
	c := startDaemon(t, ctx, dir, []int{port})

	var start rpc.GroupsStartResult
	s, err := c.Stream(ctx, "groups.start", rpc.GroupsStartParams{ConfigPath: &path}, &start)
	if err != nil {
		t.Fatalf("groups.start: %v", err)
	}
	defer s.Close()

	chunks, end := collect(t, s)
	t.Cleanup(func() { killPIDs(chunks) })
	if len(chunks) != 1 || len(end.Errors) != 1 {
		t.Fatalf("chunks = %+v, end = %+v, want web reported as failed", chunks, end)
	}
	web := chunks[0]
	if web.Error == "" || web.PID == 0 || web.LogPath == "" {
		t.Fatalf("web chunk = %+v, want an error with the pid and log of the run", web)
	}
	if !strings.Contains(web.Error, strconv.Itoa(port)) || !strings.Contains(web.Error, "listen") {
		t.Errorf("error %q should say it never listened on %d", web.Error, port)
	}
}

// TestRefusesAPortTakenSinceTheLastScan: a listener that appeared after the
// daemon's last scan is still caught. The cached state is up to a couple of
// seconds old, and a server started a moment before `sonar up` is exactly the
// one a user forgets about.
func TestRefusesAPortTakenSinceTheLastScan(t *testing.T) {
	skipOnWindows(t)
	dir := isolate(t)

	// This test is about the cache, so it reads state the way the daemon does.
	snapshot = cachedSnapshot
	t.Cleanup(func() { snapshot = freshSnapshot })

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	taken := freePort(t)
	other := filepath.Join(filepath.Dir(dir), "elsewhere")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	path := writeConfig(t, dir, fmt.Sprintf("name: itest\nservices:\n  - name: web\n    cmd: %s\n    port: %d\n",
		serviceCmd(t), taken))
	c := startDaemonWith(t, ctx, foreignScan(dir, nil, other, taken, 4242, "squatter"))

	// Prime the cache while the port is still free.
	var snap json.RawMessage
	if err := c.Call(ctx, "state.snapshot", rpc.StateSnapshotParams{}, &snap); err != nil {
		t.Fatalf("state.snapshot: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(taken))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var start rpc.GroupsStartResult
	s, err := c.Stream(ctx, "groups.start", rpc.GroupsStartParams{ConfigPath: &path}, &start)
	if err != nil {
		t.Fatalf("groups.start: %v", err)
	}
	defer s.Close()
	chunks, _ := collect(t, s)
	t.Cleanup(func() { killPIDs(chunks) })
	if len(chunks) != 1 || chunks[0].PID != 0 || !strings.Contains(chunks[0].Error, "squatter") {
		t.Fatalf("chunks = %+v, want web refused for the squatter's port", chunks)
	}
}

// startWithWait runs groups.start for one service with the given
// wait_timeout_ms and returns its chunk once the stream ends.
func startWithWait(t *testing.T, cmdLine string, waitMS int64) (rpc.GroupsStartChunk, rpc.GroupsStartEnd, int) {
	t.Helper()
	dir := isolate(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	port := freePort(t)
	path := writeConfig(t, dir, fmt.Sprintf(`name: itest
services:
  - name: web
    cmd: %s
    port: %d
    env:
      SONAR_TEST_LISTEN_DELAY: 1s
`, cmdLine, port))
	c := startDaemon(t, ctx, dir, []int{port})

	var start rpc.GroupsStartResult
	s, err := c.Stream(ctx, "groups.start", rpc.GroupsStartParams{ConfigPath: &path, WaitTimeoutMS: &waitMS}, &start)
	if err != nil {
		t.Fatalf("groups.start: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	chunks, end := collect(t, s)
	t.Cleanup(func() { killPIDs(chunks) })
	if len(chunks) != 1 {
		t.Fatalf("chunks = %+v, want one", chunks)
	}
	return chunks[0], end, port
}

// TestAZeroWaitTimeoutReportsAtOnce: wait_timeout_ms 0 is the way back to
// reporting a service as soon as it is spawned, for a caller who would rather
// not wait for a slow starter.
func TestAZeroWaitTimeoutReportsAtOnce(t *testing.T) {
	skipOnWindows(t)
	web, end, port := startWithWait(t, serviceCmd(t), 0)
	if web.Error != "" || web.PID == 0 || len(end.Started) != 1 {
		t.Fatalf("web = %+v, end = %+v, want it reported started", web, end)
	}
	if dialable(port) {
		t.Fatal("the start waited for the port; with a zero wait it should not have")
	}
}

// TestAWaitTimeoutBoundsTheWait: a caller's wait_timeout_ms replaces the
// default, so a service that is not listening yet fails after that long and
// not after thirty seconds.
func TestAWaitTimeoutBoundsTheWait(t *testing.T) {
	skipOnWindows(t)
	began := time.Now()
	web, end, _ := startWithWait(t, "sleep 30", 300)
	if web.Error == "" || len(end.Errors) != 1 || !strings.Contains(web.Error, "300ms") {
		t.Fatalf("web = %+v, want it failed after 300ms", web)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("took %s, want the 300ms wait honoured", took)
	}
}

// TestANegativeWaitTimeoutIsRefused.
func TestANegativeWaitTimeoutIsRefused(t *testing.T) {
	skipOnWindows(t)
	dir := isolate(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	path := writeConfig(t, dir, "name: itest\nservices:\n  - name: web\n    cmd: sleep 1\n")
	c := startDaemon(t, ctx, dir, nil)
	neg := int64(-1)
	_, err := c.Stream(ctx, "groups.start", rpc.GroupsStartParams{ConfigPath: &path, WaitTimeoutMS: &neg}, nil)
	var re *rpc.Error
	if err == nil || !asRPCError(err, &re) || re.Data.Code != "invalid_params" {
		t.Fatalf("error = %v, want invalid_params", err)
	}
}
