package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/raskrebs/sonar/internal/daemon/client"
	"github.com/raskrebs/sonar/internal/daemon/groupstart"
	"github.com/raskrebs/sonar/internal/daemon/rpc"
	"github.com/raskrebs/sonar/internal/display"
	"github.com/raskrebs/sonar/internal/groups"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var (
	upOnly []string
	upJSON bool
)

var upCmd = &cobra.Command{
	Use:   "up [group]",
	Short: "Start a group's services from its sonar.yaml",
	Long: "Start every service the group's sonar.yaml declares, in depends_on\n" +
		"order: a service waits for the ports its dependencies declare before it\n" +
		"is started, and services that are already running are skipped. A\n" +
		"service is reported started once its own port answers, so the URL\n" +
		"printed next to it works straight away. A declared port that something\n" +
		"else already holds is reported, with what holds it, and that service\n" +
		"is not started. --wait-timeout sets how long a service may take to\n" +
		"listen (and how long a dependent waits for it); 0 reports a service\n" +
		"started as soon as it is spawned.\n\n" +
		"Each service runs detached in its own process group, with stdout and\n" +
		"stderr in ~/.config/sonar/logs/<group>/<service>.log. Stop them all\n" +
		"again with `sonar kill -g <group>`.\n\n" +
		"With no argument the group comes from the sonar.yaml at or above the\n" +
		"current directory.",
	Args: cobra.MaximumNArgs(1),
	RunE: upRun,
}

func init() {
	upCmd.Flags().StringSliceVar(&upOnly, "only", nil, "Start only these services (comma separated)")
	upCmd.Flags().BoolVar(&upJSON, "json", false, "Output as JSON")
	addWaitTimeoutFlag(upCmd.Flags())
	addHostFlag(upCmd, "Start the group on a registered remote `host` instead of this machine")
	rootCmd.AddCommand(upCmd)
}

func upRun(cmd *cobra.Command, args []string) error {
	params, cfg, err := upParams(args)
	if err != nil {
		return err
	}
	if params.WaitTimeoutMS, err = waitTimeoutParam(cmd.Flags()); err != nil {
		return err
	}

	c, err := connectForHostWrite(cmd.Context())
	if err != nil {
		return err
	}
	defer c.Close()

	if err := requireConfigSupport(c, cfg); err != nil {
		return err
	}

	var start rpc.GroupsStartResult
	stream, err := c.Stream(cmd.Context(), "groups.start", params, &start)
	if err != nil {
		return daemonError(err)
	}
	defer stream.Close()

	return consumeStart(stream, upJSON, nameWidth(cfg))
}

// upParams turns the command line into groups.start params: a name when one was
// given, the config at or above the working directory otherwise.
func upParams(args []string) (rpc.GroupsStartParams, *groups.Config, error) {
	params := rpc.GroupsStartParams{
		HostParams: hostParams(),
		Only:       upOnly,
		// The CLI is the user: a project under /workspaces or /srv is theirs
		// to start, as `sonar start -- <command>` already lets them.
		AllowOutsideHome: true,
	}
	if !onRemoteHost() {
		// The services run as if started from this shell. A remote host gets
		// nothing: this machine's PATH means nothing on another one.
		params.Env = callerEnv()
	}
	if len(args) == 1 {
		// Named from anywhere: the file is the daemon's to find, so there is
		// nothing here to check against it.
		name := strings.TrimSpace(args[0])
		params.Name = &name
		return params, nil, nil
	}
	if onRemoteHost() {
		// The config path below is a path on this machine, and the remote
		// daemon resolves groups against its own sonar.yaml files. Naming the
		// group is the only thing that can mean the same on both sides.
		return params, nil, fmt.Errorf("name the group to start on %s: `sonar up <group> --host %s`",
			remoteHostFlag, remoteHostFlag)
	}

	wd, err := os.Getwd()
	if err != nil {
		return params, nil, fmt.Errorf("resolving the working directory: %w", err)
	}
	index := groups.NewIndex()
	index.Observe(wd)
	cfg := index.Nearest(wd)
	if cfg == nil {
		// A file that is there but broken is a different problem from no file
		// at all, and saying so is the difference between a two-second fix and
		// a puzzled `ls -a`.
		if bad := index.Invalid(); len(bad) > 0 {
			return params, nil, fmt.Errorf("%s cannot be used: %w", groups.ConfigName, bad[0].Err)
		}
		return params, nil, fmt.Errorf("no %s at or above %s\nhint: `sonar init` writes one, or name a group: `sonar up <group>`",
			groups.ConfigName, shortPath(wd))
	}
	params.ConfigPath = &cfg.Path
	return params, cfg, nil
}

// addWaitTimeoutFlag gives a command that starts a project --wait-timeout.
func addWaitTimeoutFlag(fs *pflag.FlagSet) {
	fs.Duration("wait-timeout", groupstart.DependencyTimeout,
		"How long each service may take to listen on its port, and a dependent to wait for it; 0 does not wait for a service's own port")
}

// waitTimeoutParam is the wait_timeout_ms --wait-timeout sends: nothing when
// the flag was not given, so the daemon's own default applies.
func waitTimeoutParam(fs *pflag.FlagSet) (*int64, error) {
	f := fs.Lookup("wait-timeout")
	if f == nil || !f.Changed {
		return nil, nil
	}
	d, err := fs.GetDuration("wait-timeout")
	if err != nil {
		return nil, err
	}
	if d < 0 {
		return nil, fmt.Errorf("--wait-timeout cannot be negative; 0 does not wait")
	}
	ms := d.Milliseconds()
	if d > 0 && ms == 0 {
		// Under a millisecond is still a wait, not "do not wait".
		ms = 1
	}
	return &ms, nil
}

// consumeStart prints one line per service as the daemon reports it, then the
// summary. It exits non-zero when any service failed to start (spec, "Error
// handling": a partial failure is still a failure).
func consumeStart(stream *client.Stream, asJSON bool, width int) error {
	var chunks []rpc.GroupsStartChunk

	for chunk := range stream.Chunks() {
		var c rpc.GroupsStartChunk
		if err := json.Unmarshal(chunk, &c); err != nil {
			continue
		}
		chunks = append(chunks, c)
		if !asJSON {
			printStartChunk(c, width)
		}
	}

	end := <-stream.End()
	if end.Err != nil {
		return daemonError(end.Err)
	}
	var summary rpc.GroupsStartEnd
	if err := end.Decode(&summary); err != nil {
		return err
	}

	if asJSON {
		if err := writeJSON(struct {
			Services []rpc.GroupsStartChunk `json:"services"`
			rpc.GroupsStartEnd
		}{Services: chunks, GroupsStartEnd: summary}); err != nil {
			return err
		}
	} else {
		printStartSummary(summary)
	}
	if len(summary.Errors) > 0 {
		return errSilent
	}
	return nil
}

// nameWidth is the longest service name in cfg, so the lines a start prints
// line up; 0 when the file is the daemon's to find.
func nameWidth(cfg *groups.Config) int {
	width := 0
	if cfg != nil {
		for _, s := range cfg.Services {
			width = max(width, len(s.Name))
		}
	}
	return width
}

// urlWidth fits the longest URL a service can be given, so a four-digit port's
// pid lines up under a five-digit one's.
var urlWidth = len(groups.URL(65535))

func printStartChunk(c rpc.GroupsStartChunk, width int) {
	name := display.Bold(padRight(c.Service, width))
	switch {
	case c.Error != "":
		fmt.Printf("  %s %s  %s\n", display.Red("x"), name, display.Dim(c.Error))
	case c.Skipped:
		reason := c.Reason
		if reason == "" {
			reason = "already running"
		}
		fmt.Printf("  %s %s  %s\n", display.Dim("-"), name, display.Dim(reason))
	default:
		// The address, not the port number: a terminal makes a URL clickable,
		// and opening the thing you just started is the next thing you do.
		where := display.Dim(fmt.Sprintf("pid %d  %s", c.PID, shortPath(c.LogPath)))
		if c.Port > 0 {
			url := groups.URL(c.Port)
			where = display.Underline(url) + padRight("", urlWidth-len(url)) + "  " + where
		}
		fmt.Printf("  %s %s  %s\n", display.Green("✓"), name, where)
	}
}

func printStartSummary(end rpc.GroupsStartEnd) {
	parts := []string{fmt.Sprintf("%d started", len(end.Started))}
	if len(end.Skipped) > 0 {
		parts = append(parts, fmt.Sprintf("%d already running", len(end.Skipped)))
	}
	if len(end.Errors) > 0 {
		parts = append(parts, display.Red(fmt.Sprintf("%d failed", len(end.Errors))))
	}
	fmt.Printf("\n%s\n", display.Dim(strings.Join(parts, ", ")))
}

// shortPath renders a path under the home directory as ~/….
func shortPath(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || path == "" || !strings.HasPrefix(path, home) {
		return path
	}
	rel, err := filepath.Rel(home, path)
	if err != nil {
		return path
	}
	return filepath.Join("~", rel)
}
