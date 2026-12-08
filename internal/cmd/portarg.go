package cmd

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"github.com/raskrebs/sonar/internal/daemon/rpc"
	"github.com/raskrebs/sonar/internal/groups"
)

// parsePort reads a `<port>` argument. A number outside 1-65535 is refused
// here, so `sonar open 0` says so instead of opening a page that cannot load.
func parsePort(arg string) (int, error) {
	p, err := strconv.Atoi(arg)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("invalid port: %s", arg)
	}
	return p, nil
}

// resolvePort reads a `<port|service>` argument. A number is a port. Anything
// else names a service in the nearest sonar.yaml, whose port under `port: auto`
// differs in every checkout: `sonar open web` finds it instead of making you
// look it up. A remote host's services are not in a file on this machine, so
// there only a number will do.
func resolvePort(ctx context.Context, arg string, remote bool) (int, error) {
	if _, err := strconv.Atoi(arg); err == nil || remote {
		return parsePort(arg)
	}
	cfg, svc, err := namedService(arg)
	if err != nil {
		return 0, err
	}
	switch {
	case svc.Port > 0:
		return svc.Port, nil
	case !svc.PortAuto:
		return 0, fmt.Errorf("%s declares no port in %s", arg, shortPath(cfg.Path))
	}

	// A `port: auto` service's port is the one its run was given. Looking it
	// up must not claim anything, so this reads the runs rather than asking
	// groups.env, which claims a port for every service not yet running.
	run, err := serviceRun(ctx, cfg, svc.Name)
	if err != nil {
		return 0, err
	}
	if run.Status == "running" {
		if run.PortHint != nil && *run.PortHint > 0 {
			return *run.PortHint, nil
		}
		if len(run.Ports) > 0 {
			return run.Ports[0], nil
		}
	}
	return 0, notRunningError(arg)
}

// portlessServiceLog is the run of a service that holds no port, like a
// worker: it has no port to name, but sonar started it and wrote its output
// to a file. It is nil, with no error, when arg is not such a service, and
// the caller goes on to read arg as a port or a service with one.
func portlessServiceLog(ctx context.Context, arg string) (*rpc.RunRecord, error) {
	if _, err := strconv.Atoi(arg); err == nil {
		return nil, nil
	}
	cfg, svc, err := namedService(arg)
	if err != nil || svc.Port > 0 || svc.PortAuto {
		return nil, nil
	}
	run, err := serviceRun(ctx, cfg, svc.Name)
	if err != nil {
		return nil, err
	}
	if run.LogPath == "" {
		return nil, notRunningError(arg)
	}
	return run, nil
}

// namedService finds the service arg names in the nearest sonar.yaml.
func namedService(arg string) (*groups.Config, groups.Service, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, groups.Service{}, fmt.Errorf("resolving the working directory: %w", err)
	}
	cfg, err := nearestConfig(wd, fmt.Sprintf("%q is not a port number, so it was read as the name of a service in a %s", arg, groups.ConfigName))
	if err != nil {
		return nil, groups.Service{}, err
	}
	svc, ok := cfg.ServiceNamed(arg)
	if !ok {
		return nil, groups.Service{}, unknownService(cfg, arg)
	}
	return cfg, svc, nil
}

// serviceRun is the daemon's live run of a service from cfg. It errors when
// the service is not running, or when there is no daemon to ask.
func serviceRun(ctx context.Context, cfg *groups.Config, name string) (*rpc.RunRecord, error) {
	if noDaemonFlag {
		return nil, fmt.Errorf("%s is started by the sonar daemon, which --no-daemon leaves out\nhint: pass its port, or drop --no-daemon", name)
	}
	c, err := dialDaemon(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s is started by the sonar daemon, which is not running\nhint: `sonar up --only %s` starts both", name, name)
	}
	defer c.Close()
	var out rpc.RunsListResult
	if err := c.Call(ctx, "runs.list", rpc.Empty{}, &out); err != nil {
		return nil, daemonError(err)
	}
	for i := range out.Runs {
		r := &out.Runs[i]
		if r.Name == name && r.ConfigPath == cfg.Path && r.Status != "exited" {
			return r, nil
		}
	}
	return nil, notRunningError(name)
}

func notRunningError(name string) error {
	return fmt.Errorf("%s is not running\nhint: `sonar up --only %s` starts it", name, name)
}
