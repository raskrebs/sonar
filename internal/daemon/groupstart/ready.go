package groupstart

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/raskrebs/sonar/internal/daemon"
	"github.com/raskrebs/sonar/internal/daemon/runsreg"
	"github.com/raskrebs/sonar/internal/groups"
	"github.com/raskrebs/sonar/internal/scanner"
	"github.com/raskrebs/sonar/internal/spawn"
	"github.com/raskrebs/sonar/internal/state"
)

// portTaken reports why a service cannot have its port, or "" when it can.
// It is asked only after alreadyRunning said no, so anything listening on the
// port is not this group's service: it is another project's, or nobody's.
// Starting into it anyway would print a tick for a service that never got
// its port, and leave a URL that answers with somebody else's server.
//
// The cached state can be a couple of seconds old, so a hit there, or
// anything answering on the loopback port, is settled by a fresh scan: a
// listener that stopped a moment ago is not held against the service, and one
// that started a moment ago is not missed. The verdict is always the scan's,
// because only the scan can say who the holder is.
func portTaken(rt *daemon.Runtime, group string, svc groups.Service, book *addressBook) string {
	if !svc.HasPort() {
		return ""
	}
	port, err := book.port(svc.Name)
	if err != nil || port == 0 {
		// start reports a port that cannot be resolved, as it always has.
		return ""
	}
	if _, held := holderOf(snapshot(rt), group, svc.Name, port); !held && !answers(port) {
		return ""
	}
	snap, err := rt.Scanner.Rescan(scanner.Include{})
	if err != nil {
		return ""
	}
	holder, held := holderOf(snap, group, svc.Name, port)
	if !held {
		return ""
	}
	return fmt.Sprintf("port %d is already taken by %s; free it with `sonar kill %d` if it is yours to stop, or give %s another port in %s",
		port, describeHolder(holder), port, svc.Name, groups.ConfigName)
}

// answers reports whether anything accepts a connection on port over IPv4 or
// IPv6 loopback.
func answers(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 200*time.Millisecond)
		if err == nil {
			conn.Close()
			return true
		}
	}
	return false
}

// holderOf finds a listener on port that is not this service's own run.
func holderOf(snap state.Snapshot, group, service string, port int) (state.Port, bool) {
	for _, p := range snap.Ports {
		if p.Port != port {
			continue
		}
		if p.Run != nil && p.Run.Group == group && p.Run.Name == service {
			continue
		}
		return p, true
	}
	return state.Port{}, false
}

// describeHolder names what holds a port the way a person goes looking for
// it: the process or container, its pid, and the project it belongs to.
func describeHolder(p state.Port) string {
	who := p.Process
	if p.Docker != nil && p.Docker.Container != "" {
		who = "container " + p.Docker.Container
	}
	if who == "" {
		who = "another process"
	}
	var about []string
	if p.PID > 0 {
		about = append(about, fmt.Sprintf("pid %d", p.PID))
	}
	switch {
	case p.Group != nil && *p.Group != "":
		about = append(about, "group "+*p.Group)
	case p.ProjectRoot != nil && *p.ProjectRoot != "":
		about = append(about, "in "+*p.ProjectRoot)
	case p.Cwd != "":
		about = append(about, "in "+p.Cwd)
	}
	if len(about) == 0 {
		return who
	}
	return who + " (" + strings.Join(about, ", ") + ")"
}

// awaitOwnPort blocks until a service sonar just spawned is listening on
// its port, the same way a dependent waits for it. A service with no port
// has nothing to wait for. A run that exits with an error before it listens
// fails at once, with what it last logged; one that exits cleanly may have
// handed off to something that listens later (`docker compose up -d`), so
// the wait goes on until the timeout. A zero timeout does not wait. On a timeout the run is left running:
// it may be a slow starter, and its log is the place to find out.
func awaitOwnPort(ctx context.Context, rt *daemon.Runtime, group string, svc groups.Service, h *spawn.Handle, timeout time.Duration) error {
	port := h.PortHint
	if !svc.HasPort() || port == 0 || timeout <= 0 {
		return nil
	}
	deadline := time.Now().Add(timeout)
	for {
		if listening(snapshot(rt), group, svc, port) {
			return nil
		}
		exit, exited := exitOf(h)
		if exited && exit.Code != 0 {
			msg := fmt.Sprintf("exited with code %d before listening on port %d", exit.Code, port)
			if last := lastLine(exit.LastLines); last != "" {
				msg += ": " + last
			}
			return fmt.Errorf("%s", msg)
		}
		if time.Now().After(deadline) {
			if exited {
				return fmt.Errorf("exited without listening on port %d within %s", port, timeout)
			}
			return fmt.Errorf("not listening on port %d after %s; pid %d is still running, its log says why",
				port, timeout, h.PID)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(dependencyPoll):
		}
	}
}

// exitOf reports how a run ended, once it has.
func exitOf(h *spawn.Handle) (runsreg.Exit, bool) {
	if _, live := runsreg.Default.Lookup(h.PID); live {
		return runsreg.Exit{}, false
	}
	for _, e := range runsreg.Default.Exits() {
		if e.ID == h.ID {
			return e, true
		}
	}
	return runsreg.Exit{}, false
}

// lastLine is the last non-blank line of a log tail.
func lastLine(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			return s
		}
	}
	return ""
}
