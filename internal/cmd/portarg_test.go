package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/raskrebs/sonar/internal/daemon/rpc"
	"github.com/raskrebs/sonar/internal/groups"
)

// TestPortCommandsRefuseANumberThatIsNotAPort: nothing can listen on 0 or
// 70000, so the commands say so before scanning, tailing or opening a browser.
func TestPortCommandsRefuseANumberThatIsNotAPort(t *testing.T) {
	cmds := map[string]func() error{
		"info":   func() error { return infoCmd.RunE(infoCmd, []string{"70000"}) },
		"logs":   func() error { return logsCmd.RunE(logsCmd, []string{"0"}) },
		"open":   func() error { return openCmd.RunE(openCmd, []string{"0"}) },
		"attach": func() error { return attachCmd.RunE(attachCmd, []string{"-1"}) },
	}
	for name, run := range cmds {
		t.Run(name, func(t *testing.T) {
			err := run()
			if err == nil || !strings.Contains(err.Error(), "invalid port") {
				t.Errorf("err = %v, want invalid port", err)
			}
		})
	}
}

func TestParsePort(t *testing.T) {
	for arg, ok := range map[string]bool{"1": true, "3000": true, "65535": true, "0": false, "65536": false, "-80": false, "web": false} {
		_, err := parsePort(arg)
		if (err == nil) != ok {
			t.Errorf("parsePort(%q) err = %v, want ok=%v", arg, err, ok)
		}
	}
}

// TestResolvePortByServiceName: in a project, a service's name stands in for
// its port, and each way that can fail says which.
func TestResolvePortByServiceName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, groups.ConfigName), []byte(
		"name: demo\nservices:\n"+
			"  - name: db\n    cmd: docker compose up db\n    port: 5432\n"+
			"  - name: web\n    cmd: npm run dev\n    port: auto\n"+
			"  - name: worker\n    cmd: node worker.js\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, dir)
	noDaemonFlag = true
	t.Cleanup(func() { noDaemonFlag = false })
	ctx := context.Background()

	if p, err := resolvePort(ctx, "db", false); err != nil || p != 5432 {
		t.Errorf("db = %d, %v; want its declared 5432", p, err)
	}
	if p, err := resolvePort(ctx, "3000", false); err != nil || p != 3000 {
		t.Errorf("3000 = %d, %v; a number is a port", p, err)
	}
	for arg, want := range map[string]string{
		"web":    "--no-daemon leaves out",
		"worker": "declares no port",
		"nope":   `no service "nope"`,
	} {
		if _, err := resolvePort(ctx, arg, false); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", arg, err, want)
		}
	}
	if _, err := resolvePort(ctx, "db", true); err == nil || !strings.Contains(err.Error(), "invalid port") {
		t.Errorf("db on a remote host: err = %v, want invalid port", err)
	}
}

// TestServiceNamesComplete: the names a `<port|service>` argument accepts are
// offered by tab, the portless ones left out.
func TestServiceNamesComplete(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, groups.ConfigName), []byte(
		"name: demo\nservices:\n"+
			"  - name: web\n    cmd: npm run dev\n    port: auto\n"+
			"  - name: worker\n    cmd: node worker.js\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, dir)
	got, _ := completePortOrService(openCmd, nil, "")
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "web\t") {
		t.Errorf("completions lack web:\n%s", joined)
	}
	if strings.Contains(joined, "worker\t") {
		t.Errorf("completions offer worker, which has no port:\n%s", joined)
	}
	got, _ = completePortOrAnyService(logsCmd, nil, "")
	if !strings.Contains(strings.Join(got, "\n"), "worker\t") {
		t.Errorf("sonar logs completions lack worker, which it follows:\n%s", strings.Join(got, "\n"))
	}
}

// TestLogsTakesAPortlessService: a worker has no port, but its output is in
// the file sonar wrote, so `sonar logs worker` is about the worker and says
// when it is not running rather than that it has no port.
func TestLogsTakesAPortlessService(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, groups.ConfigName), []byte(
		"name: demo\nservices:\n"+
			"  - name: web\n    cmd: npm run dev\n    port: auto\n"+
			"  - name: worker\n    cmd: node worker.js\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, dir)
	ctx := context.Background()

	noDaemonReachable(t)
	run, err := portlessServiceLog(ctx, "worker")
	if run != nil || err == nil || !strings.Contains(err.Error(), "daemon, which is not running") {
		t.Errorf("worker: run = %v, err = %v; want it taken, and the daemon not running", run, err)
	}
	for _, arg := range []string{"web", "3000", "nope"} {
		if run, err := portlessServiceLog(ctx, arg); run != nil || err != nil {
			t.Errorf("%s: run = %v, err = %v; want it left to the port path", arg, run, err)
		}
	}
}

// TestResolvingAnAutoPortClaimsNothing: looking up where `web` runs is a
// question, so it must not claim ports for web or its siblings the way
// starting them would.
func TestResolvingAnAutoPortClaimsNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, groups.ConfigName), []byte(
		"name: demo\nservices:\n"+
			"  - name: web\n    cmd: npm run dev\n    port: auto\n"+
			"  - name: api\n    cmd: npm run api\n    port: auto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, dir)
	resetRouting(t)
	startTestDaemon(t, nil)
	ctx := context.Background()

	if _, err := resolvePort(ctx, "web", false); err == nil || !strings.Contains(err.Error(), "web is not running") {
		t.Errorf("err = %v, want web is not running", err)
	}
	c, err := dialDaemon(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var out rpc.ClaimsListResult
	if err := c.Call(ctx, "claims.list", rpc.Empty{}, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Claims) != 0 {
		t.Errorf("resolving web left claims behind: %+v", out.Claims)
	}
}

// TestNoDaemonSaysWhyAnAutoPortIsUnknown: with the daemon down, sonar cannot
// know web's port, and saying "not running" would send you to start a
// second copy of something that may be running fine.
func TestNoDaemonSaysWhyAnAutoPortIsUnknown(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, groups.ConfigName), []byte(
		"name: demo\nservices:\n  - name: web\n    cmd: npm run dev\n    port: auto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, dir)
	resetRouting(t)
	noDaemonReachable(t)
	_, err := resolvePort(context.Background(), "web", false)
	if err == nil || !strings.Contains(err.Error(), "daemon, which is not running") {
		t.Errorf("err = %v, want the daemon named as the reason", err)
	}
}

// TestServiceNameWithABrokenConfigSaysWhy: a sonar.yaml that does not load
// is reported, not passed off as no sonar.yaml at all.
func TestServiceNameWithABrokenConfigSaysWhy(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, groups.ConfigName), []byte(
		"name: demo\nservices:\n"+
			"  - name: web\n    cmd: a\n    port: 3000\n"+
			"  - name: web\n    cmd: b\n    port: 3001\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, dir)
	_, err := resolvePort(context.Background(), "web", false)
	if err == nil || !strings.Contains(err.Error(), "cannot be used") {
		t.Errorf("err = %v, want the config's own error", err)
	}
}
