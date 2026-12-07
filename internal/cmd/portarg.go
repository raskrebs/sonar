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
	wd, err := os.Getwd()
	if err != nil {
		return 0, fmt.Errorf("invalid port: %s", arg)
	}
	index := groups.NewIndex()
	index.Observe(wd)
	cfg := index.NearestFor(wd)
	if cfg == nil {
		return 0, fmt.Errorf("invalid port: %s\nhint: a service name is looked up in the %s at or above this directory, and there is none", arg, groups.ConfigName)
	}
	svc, ok := cfg.ServiceNamed(arg)
	if !ok {
		return 0, unknownService(cfg, arg)
	}
	switch {
	case svc.Port > 0:
		return svc.Port, nil
	case !svc.PortAuto:
		return 0, fmt.Errorf("%s declares no port in %s", arg, shortPath(cfg.Path))
	}

	// A `port: auto` service's port is the daemon's to know.
	notRunning := fmt.Errorf("%s is not running\nhint: `sonar up --only %s` starts it", arg, arg)
	c := daemonClient(ctx)
	if c == nil {
		return 0, notRunning
	}
	defer c.Close()
	if err := requireEnvSupport(c); err != nil {
		return 0, err
	}
	var res rpc.GroupsEnvResult
	if err := c.Call(ctx, "groups.env", rpc.GroupsEnvParams{ConfigPath: &cfg.Path}, &res); err != nil {
		return 0, daemonError(err)
	}
	row, ok := serviceRow(res, arg)
	if !ok || row.Source != "running" || row.Port == 0 {
		return 0, notRunning
	}
	return row.Port, nil
}
