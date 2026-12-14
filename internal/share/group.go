package share

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/raskrebs/sonar/internal/daemon/rpc"
	"github.com/raskrebs/sonar/internal/groups"
	"github.com/raskrebs/sonar/internal/state"
	"github.com/raskrebs/sonar/internal/tunnel"
)

// GroupService is the service name a whole-project share is keyed on.
//
// The relay keys a share on (account, repo, worktree, service), and a project
// share is not a service. "*" cannot be a service name in a sonar.yaml that a
// person would write, so it never collides with a share of one service of the
// same checkout: sharing `web` and sharing the whole project are two
// reservations, and each keeps its own URL.
const GroupService = "*"

// groupPlan is a whole-project share worked out from the project's sonar.yaml
// and the services' current state: the routes with their live ports, and every
// check that was made on the way.
type groupPlan struct {
	group  state.Group
	cfg    *groups.Config
	routes []state.ShareRoute
	checks []rpc.ShareCheck
	// restart names the running services that read ${public_url} and so are
	// still running with the address they were started with.
	restart []string
}

func (p *groupPlan) ok() bool {
	for _, c := range p.checks {
		if !c.OK {
			return false
		}
	}
	return true
}

func (p *groupPlan) pass(text string) {
	p.checks = append(p.checks, rpc.ShareCheck{OK: true, Text: text})
}
func (p *groupPlan) fail(text, hint string) {
	p.checks = append(p.checks, rpc.ShareCheck{OK: false, Text: text, Hint: hint})
}

// CreateGroup is `share.create` with a group: one address for the project,
// the gateway on this machine routing each path to its service.
//
// Everything is decided by the project's share_routes and the services' own
// answers. Nothing is inferred: a service with no route is not reachable, a
// route to a service that is not running or does not speak HTTP is refused,
// and the same project in the same state always gets the same answer.
func (m *Manager) CreateGroup(ctx context.Context, snap state.Snapshot, p rpc.ShareCreateParams) (state.Share, []string, []rpc.ShareCheck, error) {
	reach := strings.TrimSpace(strings.ToLower(p.Reach))
	if !p.Check {
		switch reach {
		case ReachPublic:
		case ReachLAN:
			return state.Share{}, nil, nil, rpc.NewError(rpc.CodeUnsupported,
				"sharing on the LAN is not built yet",
				"`--public` works today; a LAN share is a listener on this machine and is still to come")
		case "":
			return state.Share{}, nil, nil, rpc.NewError(rpc.CodeInvalidParams,
				`a reach is required: "lan" for this network, "public" for the internet`,
				"there is no default, because the two are too far apart to pick by accident")
		default:
			return state.Share{}, nil, nil, rpc.Errorf(rpc.CodeInvalidParams,
				"%q is not a reach; use \"lan\" or \"public\"", p.Reach)
		}
	}
	ttl := TTLWhileItRuns
	if p.TTL != nil {
		normalized, ok := NormalizeTTL(*p.TTL)
		if !ok {
			return state.Share{}, nil, nil, rpc.Errorf(rpc.CodeInvalidParams,
				"%q is not a ttl; use %q, %q or %q", *p.TTL, TTLWhileItRuns, TTLOneHour, TTLOneDay)
		}
		ttl = normalized
	}

	name, err := groupFor(snap, p)
	if err != nil {
		return state.Share{}, nil, nil, err
	}
	plan, err := m.planGroup(ctx, snap, name)
	if err != nil {
		return state.Share{}, nil, nil, err
	}
	if p.Check || !plan.ok() {
		return state.Share{}, nil, plan.checks, nil
	}

	t := target{
		Group:    plan.group.Name,
		Repo:     strings.TrimSpace(plan.group.Repo),
		Worktree: worktreeColumn(plan.group),
		Service:  GroupService,
		Port:     entryPort(plan.routes),
	}
	if t.Repo == "" {
		return state.Share{}, nil, plan.checks, rpc.NewError(rpc.CodeInvalidParams,
			"this project has no repository to key its address on",
			"a whole-project share keeps the same URL per checkout, which needs a git repository")
	}
	if existing, ok := m.liveFor(t); ok {
		return existing.snapshot(), nil, plan.checks, nil
	}

	req, err := m.request(t, ttl, p.Replace)
	if err != nil {
		return state.Share{}, nil, plan.checks, err
	}
	view, err := m.publish(ctx, req, t)
	if err != nil {
		return state.Share{}, nil, plan.checks, err
	}
	token, err := m.session.Token()
	if err != nil {
		return state.Share{}, nil, plan.checks, err
	}

	row := m.viewToShare(view, ReachPublic)
	row.Status = "connecting"
	group := plan.group.Name
	row.TargetGroup = &group
	row.TargetService = nil
	row.TargetPort = t.Port
	row.Routes = plan.routes
	if row.CreatedAt == "" {
		row.CreatedAt = m.now().UTC().Format(time.RFC3339)
	}

	l := &live{share: row, slug: view.Slug, target: t, ttl: ttl, done: make(chan struct{})}
	m.mu.Lock()
	m.shares[row.ID] = l
	m.mu.Unlock()

	ready := make(chan struct{})
	var readyOnce sync.Once
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	l.cancel = cancel

	routes := make([]tunnel.Route, 0, len(plan.routes))
	for _, r := range plan.routes {
		routes = append(routes, tunnel.Route{Prefix: r.Prefix, Port: r.Port, Strip: r.Strip, Service: r.Service})
	}
	cfg := tunnel.Config{
		RelayURL: m.controlURL(),
		Key:      token,
		Share:    view.Slug,
		Routes:   routes,
		Client:   "sonar-daemon",
		Logger:   m.log.With("share", view.Slug, "group", group),
		OnStatus: func(s tunnel.Status) {
			l.onStatus(s)
			if s.State == tunnel.StateConnected {
				readyOnce.Do(func() { close(ready) })
			}
		},
		OnRequest: func(entry tunnel.RequestLog) { l.record(entry) },
	}
	go func() {
		defer close(l.done)
		err := m.dial(runCtx, cfg)
		readyOnce.Do(func() { close(ready) })
		m.finished(l, err)
	}()

	select {
	case <-ready:
	case <-time.After(m.connectTimeout):
	case <-ctx.Done():
	}

	var notes []string
	if len(plan.restart) > 0 {
		only := strings.Join(plan.restart, ",")
		notes = append(notes, fmt.Sprintf(
			"%s %s ${public_url} and still %s the old address. Restart to give %s the share URL:",
			strings.Join(plan.restart, ", "), plural(len(plan.restart), "reads", "read"),
			plural(len(plan.restart), "has", "have"), plural(len(plan.restart), "it", "them")),
			fmt.Sprintf("sonar down --only %s && sonar up --only %s", only, only))
	}
	out := l.snapshot()
	m.log.Info("project share published", "slug", view.Slug, "url", out.URL,
		"group", group, "routes", len(plan.routes), "status", out.Status, "ttl", ttl)
	return out, notes, plan.checks, nil
}

// planGroup resolves a group to its routes and runs every check. An error is
// a project that cannot be planned at all (no such group, no sonar.yaml); a
// failed check is a plan that is not ok.
func (m *Manager) planGroup(ctx context.Context, snap state.Snapshot, name string) (*groupPlan, error) {
	if name == "" {
		return nil, rpc.NewError(rpc.CodeInvalidParams, "name the project to share",
			"`sonar share <project> --public`, where <project> is a name from `sonar list`")
	}
	group, ok := groupNamed(snap, name)
	if !ok {
		return nil, rpc.NewError(rpc.CodeNotFound,
			fmt.Sprintf("no project here is called %q", name), projectHint(snap))
	}
	if group.ConfigPath == nil || *group.ConfigPath == "" {
		hint := "run `sonar init` in the project, add share_routes, and commit the file"
		if others := checkoutsWithConfig(snap, group); len(others) > 0 {
			hint = fmt.Sprintf("%s is the checkout at %s; %s of the same repository %s one: `sonar share %s`, "+
				"or run `sonar share` inside the checkout you mean",
				group.Name, rootOf(group), strings.Join(others, ", "),
				plural(len(others), "has", "have"), others[0])
		}
		return nil, rpc.NewError(rpc.CodeInvalidParams,
			fmt.Sprintf("%s has no sonar.yaml, so it has no share_routes", group.Name), hint)
	}
	cfg, err := groups.Load(*group.ConfigPath)
	if err != nil {
		return nil, rpc.NewError(rpc.CodeInvalidParams, err.Error(), "fix the file and try again")
	}

	plan := &groupPlan{group: group, cfg: cfg}
	if len(cfg.ShareRoutes) == 0 {
		plan.fail(fmt.Sprintf("%s has no %s", relPath(cfg), groups.FieldShareRoutes),
			"add the paths to share, for example:\n  share_routes:\n    /: "+firstService(cfg))
		return plan, nil
	}
	plan.pass(fmt.Sprintf("%s is valid: %d share %s", relPath(cfg), len(cfg.ShareRoutes), plural(len(cfg.ShareRoutes), "route", "routes")))

	routed := map[string]bool{}
	for _, r := range cfg.ShareRoutes {
		routed[r.Service] = true
		row, found := serviceRow(group, r.Service)
		port := servicePort(row)
		switch {
		case !found || !row.Running || port == 0:
			plan.fail(fmt.Sprintf("%-8s → %s is not running", r.Prefix, r.Service),
				"start it with `sonar up`, then share again")
			continue
		}
		res, perr := m.probeFn(ctx, net.JoinHostPort("localhost", strconv.Itoa(port)))
		switch {
		case perr != nil:
			plan.fail(fmt.Sprintf("%-8s → %s :%d is not answering", r.Prefix, r.Service, port), "")
			continue
		case res.verdict == speaksTLS:
			plan.fail(fmt.Sprintf("%-8s → %s :%d speaks HTTPS", r.Prefix, r.Service, port),
				"a share forwards plain HTTP to the local port; run it without TLS")
			continue
		case !res.verdict.ok():
			plan.fail(fmt.Sprintf("%-8s → %s :%d does not answer HTTP", r.Prefix, r.Service, port),
				"only HTTP services can have a share route")
			continue
		}
		strip := ""
		if r.Strip {
			strip = ", prefix stripped"
		}
		plan.pass(fmt.Sprintf("%-8s → %s :%d answers HTTP%s", r.Prefix, r.Service, port, strip))
		plan.routes = append(plan.routes, state.ShareRoute{Prefix: r.Prefix, Service: r.Service, Port: port, Strip: r.Strip})
	}

	var private []string
	for _, s := range cfg.Services {
		if !routed[s.Name] && s.HasPort() {
			private = append(private, s.Name)
		}
	}
	if len(private) > 0 {
		plan.pass(fmt.Sprintf("%s %s no route and %s private", strings.Join(private, ", "),
			plural(len(private), "has", "have"), plural(len(private), "stays", "stay")))
	}

	for _, s := range cfg.Services {
		if !groups.ServiceUsesPublicURL(s) {
			continue
		}
		row, found := serviceRow(group, s.Name)
		if found && row.Running {
			plan.restart = append(plan.restart, s.Name)
		}
	}
	if len(plan.restart) > 0 {
		sort.Strings(plan.restart)
		plan.pass(fmt.Sprintf("%s %s ${public_url}; restart after sharing to pick up the address",
			strings.Join(plan.restart, ", "), plural(len(plan.restart), "reads", "read")))
	}
	return plan, nil
}

// PublicURL is the URL of a live share of the whole group, if this daemon is
// holding one. It is what ${public_url} expands to while the project is shared.
func (m *Manager) PublicURL(group string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.shares {
		snap := l.snapshot()
		if l.target.Service == GroupService && l.target.Group == group && isLive(snap.Status) && snap.URL != "" {
			return snap.URL, true
		}
	}
	return "", false
}

// groupFor is the group a project share names: by its sonar.yaml when the
// caller gave one (a CLI run inside a checkout), else by name. A name is
// matched exactly and never widened to another checkout of the repository:
// which checkout is shared decides which code and which ports are public.
func groupFor(snap state.Snapshot, p rpc.ShareCreateParams) (string, error) {
	if p.ConfigPath == nil || strings.TrimSpace(*p.ConfigPath) == "" {
		if p.Group == nil {
			return "", nil
		}
		return strings.TrimSpace(*p.Group), nil
	}
	want := filepath.Clean(*p.ConfigPath)
	for _, g := range snap.Groups {
		if state.IsLocalhost(g.Host) && g.ConfigPath != nil && filepath.Clean(*g.ConfigPath) == want {
			return g.Name, nil
		}
	}
	return "", rpc.NewError(rpc.CodeNotFound,
		fmt.Sprintf("the daemon knows no project for %s", want),
		"run `sonar up` here first, so the daemon has read the file and started the services")
}

// checkoutsWithConfig are the other checkouts of g's repository that have a
// sonar.yaml, for the hint when g itself has none.
func checkoutsWithConfig(snap state.Snapshot, g state.Group) []string {
	var out []string
	for _, o := range snap.Groups {
		if o.Name == g.Name || !state.IsLocalhost(o.Host) || o.Repo != g.Repo {
			continue
		}
		if o.ConfigPath != nil && *o.ConfigPath != "" {
			out = append(out, o.Name)
		}
	}
	sort.Strings(out)
	return out
}

func rootOf(g state.Group) string {
	if g.RootDir != nil && *g.RootDir != "" {
		return *g.RootDir
	}
	return "an unknown path"
}

// entryRouteService is the service a project share's liveness follows: the
// "/" route's, else the first route's. Empty for a share of one port.
func entryRouteService(rs []state.ShareRoute) string {
	for _, r := range rs {
		if r.Prefix == "/" {
			return r.Service
		}
	}
	if len(rs) == 0 {
		return ""
	}
	return rs[0].Service
}

func entryPort(rs []state.ShareRoute) int {
	for _, r := range rs {
		if r.Prefix == "/" {
			return r.Port
		}
	}
	if len(rs) == 0 {
		return 0
	}
	return rs[0].Port
}

func serviceRow(g state.Group, name string) (state.Service, bool) {
	for _, s := range g.Services {
		if s.Name == name {
			return s, true
		}
	}
	return state.Service{}, false
}

func servicePort(s state.Service) int {
	if s.PortActual != nil && *s.PortActual > 0 {
		return *s.PortActual
	}
	if s.Port != nil {
		return *s.Port
	}
	return 0
}

func projectHint(snap state.Snapshot) string {
	var names []string
	for _, g := range snap.Groups {
		if state.IsLocalhost(g.Host) && g.ConfigPath != nil && *g.ConfigPath != "" {
			names = append(names, g.Name)
		}
	}
	if len(names) == 0 {
		return "`sonar list` shows the projects this machine knows about"
	}
	sort.Strings(names)
	return "projects here: " + strings.Join(names, ", ")
}

func relPath(cfg *groups.Config) string {
	if cfg.Path == "" {
		return groups.ConfigName
	}
	return shortBase(cfg.Path)
}

func shortBase(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

func firstService(cfg *groups.Config) string {
	for _, s := range cfg.Services {
		if s.HasPort() {
			return s.Name
		}
	}
	return "web"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
