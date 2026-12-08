package cmd

import "strconv"

// tailArgs is the `tail` command line for the direct path: the last lines,
// then the rest as it comes when following.
func tailArgs(paths []string, lines int, follow bool) []string {
	args := []string{"tail", "-n", strconv.Itoa(lines)}
	if follow {
		args = append(args, "-f")
	}
	return append(args, paths...)
}

// dockerLogsArgs is the same for a container, without the docker binary: a
// container's whole history can run to gigabytes.
func dockerLogsArgs(container string, lines int, follow bool) []string {
	args := []string{"logs", "--tail", strconv.Itoa(lines)}
	if follow {
		args = append(args, "-f")
	}
	return append(args, container)
}
