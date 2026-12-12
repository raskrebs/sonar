package daemon

import (
	"database/sql"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/raskrebs/sonar/internal/groups"
	"github.com/raskrebs/sonar/internal/scanner"
	"github.com/raskrebs/sonar/internal/state"
	"github.com/raskrebs/sonar/internal/store"
)

// Runtime is what the daemon hands to extension packages (contract §8). Step
// 1A.1 exposed the scanner, the logger and the process identity and 1A.4 the
// store; the process table, the port allocator and the spawn function are added
// by the steps that introduce them.
type Runtime struct {
	Version    string
	Socket     string
	BinaryPath string
	PID        int
	StartedAt  time.Time
	Logger     *slog.Logger
	Scanner    *scanner.Loop

	// ClaimTTL is the life of a port claim whose call names no ttl
	// (`claims.ttl`). Zero means claims.DefaultTTL.
	ClaimTTL time.Duration
	// Store is the daemon's SQLite database: renames, group pins, the port
	// history ring and the known `sonar.yaml` roots. Nil when the database
	// could not be opened; every user of it must cope with that.
	Store *store.Store
	// DB is the raw handle contract §8 promises extension packages. It is the
	// same connection pool Store uses.
	DB  *sql.DB
	srv *Server

	runsMu sync.RWMutex
	runs   RunRegistry
}

// RunRegistry is the set of processes `sonar start` spawned. The daemon carries
// it so the group resolver can attribute a listener to the run that owns it
// (group source `start`); internal/daemon/runsreg installs the implementation
// from its own OnStart hook, so this package never imports it (contract §8).
type RunRegistry interface {
	// Run reports the run that owns a port, matching groups.Registry so the
	// resolver can take it as-is.
	Run(p state.Port) (run state.Run, ok bool)
	// Prune drops runs whose process is gone.
	Prune()
	// GroupPIDs lists the live runs recorded under a group.
	GroupPIDs(group string) []int
	// ServicePIDs lists the live runs recorded under a group with this
	// service name, so a `groups.kill` with `only` can stop one service's
	// port-less run without touching its siblings.
	ServicePIDs(group, service string) []int
	// Stopping marks runs sonar is about to stop, so their exit is recorded
	// as stopped rather than as a crash.
	Stopping(pids []int)
}

// noRuns is the stand-in used before a registry is installed, so callers never
// have to nil-check.
type noRuns struct{}

func (noRuns) Run(state.Port) (state.Run, bool) { return state.Run{}, false }
func (noRuns) Prune()                           {}
func (noRuns) Stopping([]int)                   {}
func (noRuns) GroupPIDs(string) []int           { return nil }
func (noRuns) ServicePIDs(string, string) []int { return nil }

// SetRuns installs the run registry. Called once, from an OnStart hook.
func (r *Runtime) SetRuns(reg RunRegistry) {
	r.runsMu.Lock()
	defer r.runsMu.Unlock()
	r.runs = reg
}

// Runs is the installed run registry, or a registry that knows nothing.
func (r *Runtime) Runs() RunRegistry {
	r.runsMu.RLock()
	defer r.runsMu.RUnlock()
	if r.runs == nil {
		return noRuns{}
	}
	return r.runs
}

// RunRegistry is the installed run registry as the resolver sees it. The
// scanner reads it once per tick, so a registry installed after the daemon is
// up takes effect on the next scan.
func (r *Runtime) RunRegistry() groups.Registry { return r.Runs() }

// DBPath is the database file backing this daemon, or "" when there is none.
// daemon.status reports it.
func (r *Runtime) DBPath() string {
	if r.Store == nil {
		return ""
	}
	return r.Store.DBPath()
}

// Server returns the running server. Handlers use it for subscriber counts and
// for shutdown.
func (r *Runtime) Server() *Server { return r.srv }

// Subscribers is the number of connections currently subscribed to state.
func (r *Runtime) Subscribers() int { return r.srv.Subscribers() }

// Uptime is how long the daemon has been running.
func (r *Runtime) Uptime() time.Duration { return time.Since(r.StartedAt) }

var (
	hooksMu         sync.Mutex
	startHooks      []func(*Runtime)
	shutdownHooks   []func(graceful bool)
	disconnectHooks []func(conn uint64)
	activityHooks   = map[uint64]func() bool{}
	nextActivityID  uint64
	extraCaps       = map[string]bool{}
)

// RegisterCapability adds a family name to daemon.hello's capabilities, the
// list clients feature-detect on. A package that registers handlers for a
// namespace announces it here from the same init().
func RegisterCapability(name string) {
	if name == "" {
		return
	}
	hooksMu.Lock()
	defer hooksMu.Unlock()
	extraCaps[name] = true
}

// registeredCapabilities returns the announced extras, sorted.
func registeredCapabilities() []string {
	hooksMu.Lock()
	defer hooksMu.Unlock()
	out := make([]string, 0, len(extraCaps))
	for name := range extraCaps {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// OnStart registers a callback run once the socket is listening and the
// runtime is complete, before the first connection is accepted (contract §8).
func OnStart(f func(*Runtime)) {
	hooksMu.Lock()
	defer hooksMu.Unlock()
	startHooks = append(startHooks, f)
}

// OnDisconnect registers a callback run once for every client connection that
// goes away, with the connection's id. It is how an extension package drops
// per-connection state without this package knowing what that state is —
// internal/session uses it to forget a device flow whose terminal was closed,
// so an abandoned code is not what a later poll falls back onto.
//
// It runs on the closing connection's goroutine. Keep it short and never block.
func OnDisconnect(f func(conn uint64)) {
	hooksMu.Lock()
	defer hooksMu.Unlock()
	disconnectHooks = append(disconnectHooks, f)
}

func runDisconnectHooks(conn uint64) {
	hooksMu.Lock()
	hooks := append([]func(uint64){}, disconnectHooks...)
	hooksMu.Unlock()
	for _, f := range hooks {
		f(conn)
	}
}

// KeepAwakeWhile registers a callback the idle watchdog asks on every tick:
// while it returns true the daemon counts as busy and daemon.idle_timeout does
// not run down. It is how an extension package holds the daemon up for work
// that outlives any client connection — internal/share uses it so a live
// share is not torn down because nobody has called the daemon for a while.
// Whatever owns that work also owns when it ends: the daemon only asks.
//
// It runs on the watchdog's goroutine. Keep it cheap and never block. The
// returned func removes the callback again.
func KeepAwakeWhile(f func() bool) (remove func()) {
	hooksMu.Lock()
	defer hooksMu.Unlock()
	nextActivityID++
	id := nextActivityID
	activityHooks[id] = f
	return func() {
		hooksMu.Lock()
		delete(activityHooks, id)
		hooksMu.Unlock()
	}
}

// heldAwake reports whether any KeepAwakeWhile callback says there is work.
func heldAwake() bool {
	hooksMu.Lock()
	hooks := make([]func() bool, 0, len(activityHooks))
	for _, f := range activityHooks {
		hooks = append(hooks, f)
	}
	hooksMu.Unlock()
	for _, f := range hooks {
		if f() {
			return true
		}
	}
	return false
}

// OnShutdown registers a callback run as the daemon stops. graceful is false
// when the daemon is unwinding after a failure.
func OnShutdown(f func(graceful bool)) {
	hooksMu.Lock()
	defer hooksMu.Unlock()
	shutdownHooks = append(shutdownHooks, f)
}

func runStartHooks(rt *Runtime) {
	hooksMu.Lock()
	hooks := append([]func(*Runtime){}, startHooks...)
	hooksMu.Unlock()
	for _, h := range hooks {
		h(rt)
	}
}

// runShutdownHooks runs the shutdown callbacks in reverse registration order,
// so a package that set something up in OnStart tears it down after the
// packages that depend on it.
func runShutdownHooks(graceful bool) {
	hooksMu.Lock()
	hooks := append([]func(bool){}, shutdownHooks...)
	hooksMu.Unlock()
	for i := len(hooks) - 1; i >= 0; i-- {
		hooks[i](graceful)
	}
}
