package cmd

import "strconv"

// tailArgs is the `tail` command line for the direct path: the last -n lines,
// then the rest as it comes with --follow.
func tailArgs(paths []string) []string {
	args := []string{"tail", "-n", strconv.Itoa(logsLinesFlag)}
	if logsFollow {
		args = append(args, "-f")
	}
	return append(args, paths...)
}

// dockerLogsArgs is the same for a container, without the docker binary: a
// container's whole history can run to gigabytes.
func dockerLogsArgs(container string) []string {
	args := []string{"logs", "--tail", strconv.Itoa(logsLinesFlag)}
	if logsFollow {
		args = append(args, "-f")
	}
	return append(args, container)
}
