package cmd

import (
	"fmt"
	"strconv"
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
