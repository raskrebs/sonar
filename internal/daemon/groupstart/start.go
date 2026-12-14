// Package groupstart serves `groups.start`: it walks a `sonar.yaml`'s
// services in dependency order and spawns each one detached, streaming a chunk
// per service as it goes (contract §1). It also serves `groups.env`, which
// runs the same port resolution and starts nothing.
//
// It lives outside internal/daemon because starting a service needs the run
// registry, and the daemon package must not import it (contract §8). Linking
// this package in is what makes `groups.start` exist; internal/cmd does that
// for the `sonar` binary.
package groupstart

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/raskrebs/sonar/internal/daemon"
	"github.com/raskrebs/sonar/internal/daemon/rpc"
	"github.com/raskrebs/sonar/internal/daemon/runsreg"
	"github.com/raskrebs/sonar/internal/groups"
	"github.com/raskrebs/sonar/internal/scanner"
	"github.com/raskrebs/sonar/internal/spawn"
	"github.com/raskrebs/sonar/internal/state"
)

// DependencyTimeout bounds how long one service waits for something it
// depends_on to start listening. On a timeout the dependent service is
// reported and skipped, and the independent ones still start: a slow database
// must not mean nothing came up.
const DependencyTimeout = 30 * time.Second

// dependencyTimeout is the value actually used, so tests do not have to wait
// out the real one to see a timeout reported.
var dependencyTimeout = DependencyTimeout

// dependencyPoll is how often the wait re-reads the daemon's state. The
// scanner's own cache means a poll costs nothing until it is stale.
const dependencyPoll = 250 * time.Millisecond

func init() {
	daemon.RegisterHandler("groups.start", handleGroupsStart)
	daemon.RegisterCapability("groups")
}

func handleGroupsStart(ctx context.Context, req *daemon.Request) (any, error) {
	var p rpc.GroupsStartParams
	if err := req.Bind(&p); err != nil {
		return nil, err
	}
	cfg, err := resolveConfig(req.Runtime, p.Name, p.ConfigPath)
	if err != nil {
		return nil, err
	}
	// The group the services run under is the one the file's ports are
	// published in: `<project>@<worktree>` for a worktree's copy of a
	// committed file, never the `name:` the copy carries (step 5A.6).
	group := req.Runtime.Scanner.GroupOf(cfg)
	plan, err := groups.Plan(cfg, p.Only)
	if err != nil {
		var unknown *groups.UnknownServiceError
		if errors.As(err, &unknown) {
			return nil, rpc.NewError(rpc.CodeNotFound, unknown.Error(),
				"`sonar groups "+group+"` lists the services this file declares")
		}
		return nil, rpc.NewError(rpc.CodeInternal, err.Error(), "")
	}
	waits, err := waitsFor(p.WaitTimeoutMS)
	if err != nil {
		return nil, err
	}
	if len(plan) == 0 {
		return nil, rpc.NewError(rpc.CodeInvalidParams,
			cfg.Path+" declares no services to start",
			"add a `services:` list, or start the command yourself with `sonar start`")
	}

	rt := req.Runtime
	// One id for everything this call starts, so a client can tell the
	// services it brought up from the ones that were already running.
	meta := runsreg.Meta{ConfigPath: cfg.Path, StartID: spawn.NewID(), Origin: runsreg.Origin(req)}
	initial := rpc.GroupsStartResult{
		MutationResult: rpc.MutationResult{OK: true, Affected: []string{}},
		StartID:        meta.StartID,
	}
	return daemon.StartStream(ctx, req, initial, func(ctx context.Context, s *daemon.Stream) (any, error) {
		return run(ctx, rt, s, cfg, group, plan, p, meta, waits), nil
	})
}

// run starts the planned services one at a time, sending a chunk per service.
// A service that fails never stops the ones after it: the caller asked for the
// group, and a partial group is more useful than none.
func run(ctx context.Context, rt *daemon.Runtime, s *daemon.Stream,
	cfg *groups.Config, group string, plan []groups.Step, p rpc.GroupsStartParams,
	meta runsreg.Meta, waits waitTimes) rpc.GroupsStartEnd {

	end := rpc.GroupsStartEnd{Started: []string{}, Skipped: []string{}, Errors: []string{}}
	book := newAddressBook(rt, cfg, group)
	// The services this call could not start. One that waits on any of them is
	// not going to see its port, and waiting out the whole dependency timeout
	// to say so costs the caller thirty seconds per service down the chain.
	failed := map[string]bool{}
	fail := func(name, why string) {
		failed[name] = true
		_ = s.Send(rpc.GroupsStartChunk{Service: name, Error: why})
		end.Errors = append(end.Errors, name)
	}

	for _, step := range plan {
		if ctx.Err() != nil {
			return end
		}
		svc := step.Service

		if reason, up := alreadyRunning(rt, group, svc); up {
			_ = s.Send(rpc.GroupsStartChunk{Service: svc.Name, Skipped: true, Reason: reason})
			end.Skipped = append(end.Skipped, svc.Name)
			continue
		}

		if dep := firstFailed(step.Waits, failed); dep != "" {
			fail(svc.Name, "not started: it waits for "+dep+", which did not start")
			continue
		}

		if err := waitFor(ctx, rt, group, step.Waits, book, waits.deps); err != nil {
			if ctx.Err() != nil {
				return end
			}
			fail(svc.Name, err.Error())
			continue
		}

		if why := portTaken(rt, group, svc, book); why != "" {
			fail(svc.Name, why)
			continue
		}

		h, err := start(ctx, rt, cfg, group, svc, book, p, meta)
		if err != nil {
			rt.Logger.Warn("starting a service", "group", group, "service", svc.Name, "error", err)
			fail(svc.Name, detail(err))
			continue
		}
		chunk := rpc.GroupsStartChunk{
			Service: svc.Name, PID: h.PID, Port: h.PortHint, RunID: h.ID,
			LogPath: h.LogPath, LogOffset: h.LogOffset,
		}
		// Reported started only once its own port answers, so the address a
		// client prints next to the tick works the moment it is printed.
		if err := awaitOwnPort(ctx, rt, group, svc, h, waits.own); err != nil {
			if ctx.Err() != nil {
				return end
			}
			failed[svc.Name] = true
			chunk.Error = err.Error()
			_ = s.Send(chunk)
			end.Errors = append(end.Errors, svc.Name)
			continue
		}
		_ = s.Send(chunk)
		end.Started = append(end.Started, svc.Name)
	}
	return end
}

// waitTimes is how long one groups.start waits: for a service's dependencies,
// and for the service's own port once it is spawned (zero: not at all).
type waitTimes struct {
	deps, own time.Duration
}

// waitsFor turns the caller's wait_timeout_ms into the waits of one start.
func waitsFor(ms *int64) (waitTimes, error) {
	w := waitTimes{deps: dependencyTimeout, own: dependencyTimeout}
	switch {
	case ms == nil:
	case *ms < 0:
		return w, rpc.NewError(rpc.CodeInvalidParams, "wait_timeout_ms cannot be negative",
			"send 0 to report services started without waiting for their ports")
	case *ms == 0:
		w.own = 0
	default:
		d := time.Duration(*ms) * time.Millisecond
		w.deps, w.own = d, d
	}
	return w, nil
}

// firstFailed names the first dependency that this call failed to start, or ""
// when every one of them is still worth waiting for.
func firstFailed(deps []groups.Service, failed map[string]bool) string {
	for _, dep := range deps {
		if failed[dep.Name] {
			return dep.Name
		}
	}
	return ""
}

// start spawns one service through the run registry, so the ports it opens are
// attributed to this group and this service name. Its references are expanded
// and its environment built here, once every port it names is known.
func start(ctx context.Context, rt *daemon.Runtime, cfg *groups.Config, group string,
	svc groups.Service, book *addressBook, p rpc.GroupsStartParams,
	meta runsreg.Meta) (*spawn.Handle, error) {

	argv := spawn.SplitCmd(svc.Cmd)
	if len(argv) == 0 {
		return nil, fmt.Errorf("service %s has no cmd to run", svc.Name)
	}
	ports, err := book.forService(svc)
	if err != nil {
		return nil, err
	}
	// Expanded after splitting, so a value can never change how the command
	// splits into arguments.
	public := book.publicURL(svc, ports)
	for i := range argv {
		argv[i] = groups.ExpandPublicURL(groups.Expand(argv[i], svc.Name, ports), public)
	}
	cwd, err := runsreg.CheckCwd(cfg.ServiceDir(svc), p.AllowOutsideHome)
	if err != nil {
		return nil, err
	}
	port := ports[svc.Name]
	if groups.ServiceUsesPublicURL(svc) {
		groups.RecordPublicURL(group, svc.Name, public)
	}
	return runsreg.Spawn(ctx, rt, spawn.Request{
		Argv:     argv,
		Cwd:      cwd,
		Env:      serviceEnv(p.Env, svc, port, ports, public),
		Group:    group,
		Name:     svc.Name,
		PortHint: port,
		LogPath:  spawn.LogPath(group, svc.Name),
	}, meta)
}

// serviceEnv is the environment a service starts in, each layer winning over
// the one before: the daemon's own, the caller's (the CLI sends its shell's),
// PORT for a service with a port, and the service's own `env:` with its
// references expanded. SONAR_PORT and the other run variables are added by
// spawn on top of all of it.
func serviceEnv(caller map[string]string, svc groups.Service, port int, ports map[string]int, public string) []string {
	over := make(map[string]string, len(caller)+len(svc.Env)+1)
	for k, v := range caller {
		over[k] = v
	}
	for k, v := range serviceVars(svc, port, ports, public) {
		over[k] = v
	}
	return layer(os.Environ(), over)
}

// serviceVars is the part of a service's environment that comes from the
// file: PORT for a service with a port, and its own `env:` with every
// reference expanded. It is what `groups.env` reports, so what a caller reads
// there is byte for byte what a start would set.
func serviceVars(svc groups.Service, port int, ports map[string]int, public string) map[string]string {
	out := make(map[string]string, len(svc.Env)+1)
	if port > 0 {
		out["PORT"] = strconv.Itoa(port)
	}
	for k, v := range svc.Env {
		out[k] = groups.ExpandPublicURL(groups.Expand(v, svc.Name, ports), public)
	}
	return out
}

// publicURL is what `${public_url}` means for a service starting now: the
// live share's URL when this daemon is sharing the project, else the entry
// route's own local URL. Empty for a service that does not use it.
func (b *addressBook) publicURL(svc groups.Service, ports map[string]int) string {
	if !groups.ServiceUsesPublicURL(svc) {
		return ""
	}
	if url, ok := groups.LivePublicURL(b.group); ok {
		return url
	}
	entry, ok := b.cfg.ShareRoutes.Entry()
	if !ok {
		return ""
	}
	if port := ports[entry.Service]; port > 0 {
		return groups.URL(port)
	}
	return ""
}

// layer returns base with every key in over replaced or added.
func layer(base []string, over map[string]string) []string {
	out := make([]string, 0, len(base)+len(over))
	for _, kv := range base {
		if key, _, ok := strings.Cut(kv, "="); ok {
			if _, replaced := over[key]; replaced {
				continue
			}
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(over))
	for k := range over {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+over[k])
	}
	return out
}

// addressBook is the port every service of one file runs on, worked out once
// per groups.start and only for the services this start needs: the ones it
// spawns and the ones their cmd and env refer to. It is what ${port} and
// ${<service>.port} expand to, what PORT is set to, and what a dependent waits
// for.
type addressBook struct {
	rt    *daemon.Runtime
	cfg   *groups.Config
	group string
	live  map[string]int
	ports map[string]int
	errs  map[string]error
	// sources records where each resolved port came from, by service name,
	// as one of the rpc.PortSource values; `groups.env` reports it.
	sources map[string]string
}

func newAddressBook(rt *daemon.Runtime, cfg *groups.Config, group string) *addressBook {
	b := &addressBook{
		rt: rt, cfg: cfg, group: group,
		live: map[string]int{}, ports: map[string]int{}, errs: map[string]error{},
		sources: map[string]string{},
	}
	// A service that is already up keeps the port it is on: the run registry
	// knows the port sonar started it on, and the group row knows where
	// anything else is listening.
	for _, rec := range runsreg.Default.List() {
		if rec.Group == group && rec.PortHint > 0 {
			b.live[rec.Name] = rec.PortHint
		}
	}
	for _, g := range snapshot(rt).Groups {
		if g.Name != group {
			continue
		}
		for _, row := range g.Services {
			if _, known := b.live[row.Name]; !known && row.Running && row.PortActual != nil {
				b.live[row.Name] = *row.PortActual
			}
		}
	}
	return b
}

// port is the port a service runs on, or 0 for one that declares none. A fixed
// port is itself. A `port: auto` service that is already up keeps its port;
// one that is not gets its claim.
func (b *addressBook) port(name string) (int, error) {
	if port, ok := b.ports[name]; ok {
		return port, nil
	}
	if err, ok := b.errs[name]; ok {
		return 0, err
	}
	svc, ok := b.cfg.ServiceNamed(name)
	var (
		port int
		err  error
	)
	switch {
	case !ok || !svc.HasPort():
	case svc.Port != 0:
		port = svc.Port
		b.sources[name] = rpc.PortSourceFixed
	case b.live[name] != 0:
		port = b.live[name]
		b.sources[name] = rpc.PortSourceRunning
	default:
		port, err = daemon.AcquireServicePort(b.rt, b.cfg.Dir, name)
		b.sources[name] = rpc.PortSourceClaimed
	}
	if err != nil {
		b.errs[name] = err
		delete(b.sources, name)
		return 0, err
	}
	b.ports[name] = port
	return port, nil
}

// forService resolves the ports a service's cmd and env need: its own, and
// every service they refer to.
func (b *addressBook) forService(svc groups.Service) (map[string]int, error) {
	names := groups.Refs(svc.Cmd, svc.Name)
	for _, v := range svc.Env {
		names = append(names, groups.Refs(v, svc.Name)...)
	}
	if svc.HasPort() {
		names = append(names, svc.Name)
	}
	if groups.ServiceUsesPublicURL(svc) {
		// The fallback for ${public_url} is the entry route's own URL, so
		// its port is needed even when nothing names it directly.
		if entry, ok := b.cfg.ShareRoutes.Entry(); ok {
			names = append(names, entry.Service)
		}
	}
	out := make(map[string]int, len(names))
	for _, name := range names {
		port, err := b.port(name)
		if err != nil {
			// A claim failure keeps its code and hint — an exhausted range is
			// not_found, a held port is claim_conflict — so `groups.env` can
			// answer with them. A start chunk renders the error through
			// detail() and reads exactly as it did.
			var re *rpc.Error
			if errors.As(err, &re) {
				return nil, rpc.NewError(re.Code, "no port for "+name+": "+re.Data.Detail, re.Data.Hint)
			}
			return nil, fmt.Errorf("no port for %s: %s", name, detail(err))
		}
		out[name] = port
	}
	return out, nil
}

// alreadyRunning reports whether a service is up, and why we think so.
//
// The run registry is asked first, because it knows the instant a service has
// been spawned while the scanner only knows a second or two later: two
// `sonar up` runs in quick succession must not start the same service twice.
// The group's resolved state answers for everything sonar did not start — it
// already joins declared ports, run names and display names against what is
// listening.
func alreadyRunning(rt *daemon.Runtime, group string, svc groups.Service) (string, bool) {
	for _, rec := range runsreg.Default.List() {
		if rec.Group == group && rec.Name == svc.Name {
			return fmt.Sprintf("already started by sonar (pid %d)", rec.PID), true
		}
	}
	for _, g := range snapshot(rt).Groups {
		if g.Name != group {
			continue
		}
		for _, row := range g.Services {
			if row.Name != svc.Name || !row.Running {
				continue
			}
			if row.PortActual != nil {
				return fmt.Sprintf("already running on port %d", *row.PortActual), true
			}
			return "already running", true
		}
	}
	return "", false
}

// waitFor blocks until every dependency's port is listening, or gives up after
// DependencyTimeout. Waiting on the daemon's own state rather than on a socket
// dial is deliberate: the thing that decides a service is up has to be the
// thing every client reads.
func waitFor(ctx context.Context, rt *daemon.Runtime, group string, deps []groups.Service, book *addressBook, timeout time.Duration) error {
	if len(deps) == 0 {
		return nil
	}
	want := make(map[string]int, len(deps))
	for _, dep := range deps {
		port, err := book.port(dep.Name)
		if err != nil {
			return fmt.Errorf("%s has no port to wait for: %s", dep.Name, detail(err))
		}
		want[dep.Name] = port
	}
	deadline := time.Now().Add(timeout)
	for {
		missing := pending(rt, group, deps, want)
		if len(missing) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out after %s waiting for %s",
				timeout, strings.Join(missing, ", "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(dependencyPoll):
		}
	}
}

// pending lists the dependencies that are not listening yet.
func pending(rt *daemon.Runtime, group string, deps []groups.Service, want map[string]int) []string {
	snap := snapshot(rt)
	var missing []string
	for _, dep := range deps {
		if !listening(snap, group, dep, want[dep.Name]) {
			missing = append(missing, fmt.Sprintf("%s on port %d", dep.Name, want[dep.Name]))
		}
	}
	return missing
}

// listening reports whether a dependency is up on port. The group row is
// consulted first, because it knows a service may have bound a different port
// than the one it declared. For a fixed port the row is the answer; for an
// assigned one the raw port list is asked too, because the scanner may not
// have joined the listener to the service yet. The raw list is also the
// fallback for a dependency the resolver has no row for.
func listening(snap state.Snapshot, group string, dep groups.Service, port int) bool {
	for _, g := range snap.Groups {
		if g.Name != group {
			continue
		}
		for _, row := range g.Services {
			if row.Name != dep.Name {
				continue
			}
			if row.Running || !dep.PortAuto {
				return row.Running
			}
		}
	}
	if port == 0 {
		return true
	}
	for _, p := range snap.Ports {
		if p.Port == port {
			return true
		}
	}
	return false
}

// snapshot reads the daemon's state, scanning only when the cache is stale.
// It is a variable so tests can read fresh state on every poll instead of
// waiting out the scanner's cache.
var snapshot = cachedSnapshot

func cachedSnapshot(rt *daemon.Runtime) state.Snapshot {
	snap, err := rt.Scanner.Snapshot(scanner.Include{})
	if err != nil {
		return rt.Scanner.Cached()
	}
	return snap
}

// resolveConfig finds the `sonar.yaml` a call is about, by path or by group
// name; `groups.start` and `groups.env` locate the file the same way.
func resolveConfig(rt *daemon.Runtime, name, configPath *string) (*groups.Config, error) {
	if configPath != nil && strings.TrimSpace(*configPath) != "" {
		path := strings.TrimSpace(*configPath)
		// Read from disk every time, not from the copy the scanner holds:
		// the file watcher reloads it a moment after an edit, and `sonar up`
		// run in that moment would start the services the file used to
		// declare. The caller named the file; it gets the file as it is.
		if err := rt.Scanner.LoadConfig(path); err != nil {
			var bad *groups.ConfigError
			if errors.As(err, &bad) {
				return nil, rpc.NewError(rpc.CodeInvalidConfig, bad.Error(),
					"fix the file and try again")
			}
			return nil, rpc.NewError(rpc.CodeNotFound, "cannot read "+path+": "+err.Error(),
				"`sonar init` writes a "+groups.ConfigName+" at the repository root")
		}
		if cfg, ok := rt.Scanner.ConfigAt(path); ok {
			return cfg, nil
		}
		return nil, rpc.NewError(rpc.CodeNotFound, "no usable "+groups.ConfigName+" at "+path, "")
	}
	if name != nil && strings.TrimSpace(*name) != "" {
		group := strings.TrimSpace(*name)
		if cfg, ok := rt.Scanner.ConfigNamed(group); ok {
			return cfg, nil
		}
		return nil, rpc.NewError(rpc.CodeNotFound,
			"no group named "+group+" has a "+groups.ConfigName,
			"`sonar groups` lists the configs this daemon knows; only a group with a config can be started")
	}
	return nil, rpc.NewError(rpc.CodeInvalidParams, "name or config_path is required",
		`send {"name": "my-app"} or {"config_path": "/repo/sonar.yaml"}`)
}

// detail unwraps an rpc error so a chunk carries the message a user reads
// rather than the JSON-RPC envelope's wrapper.
func detail(err error) string {
	var re *rpc.Error
	if errors.As(err, &re) {
		return re.Data.Detail
	}
	return err.Error()
}
