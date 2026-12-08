package cmd

import (
	"fmt"
	"os/exec"

	"github.com/raskrebs/sonar/internal/docker"
	"github.com/raskrebs/sonar/internal/ports"
	"github.com/spf13/cobra"
)

var attachShell string

var attachCmd = &cobra.Command{
	Use:   "attach <port|service>",
	Short: "Attach to a running service on a port",
	Long: `Attach to a running service on a port.

For Docker containers, opens an interactive shell inside the container.
For other services, opens a raw TCP connection to the port.`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completePortOrService,
	RunE: func(cmd *cobra.Command, args []string) error {
		// Attaching is a terminal on this machine talking to a process on this
		// machine: a docker exec, or a raw TCP connection to the port. Neither
		// travels over the bridge, and pretending otherwise would open a shell
		// into the wrong container. A service name is the host's to resolve,
		// so the hint passes it on as given.
		if onRemoteHost() {
			return fmt.Errorf("attach cannot run on a remote host: it puts this terminal in front of a local process\nhint: ssh to the host and run `sonar attach %s` there",
				args[0])
		}

		port, err := resolvePort(cmd.Context(), args[0], false)
		if err != nil {
			return err
		}

		bindIP, _ := cmd.Flags().GetString("ip")

		lp, err := ports.FindByPort(port, bindIP)
		if err != nil {
			return err
		}

		// Enrich to get Docker info
		enriched := []ports.ListeningPort{*lp}
		docker.EnrichPorts(enriched)
		ports.Enrich(enriched)
		*lp = enriched[0]

		// Docker containers: exec into the container
		if lp.Type == ports.PortTypeDocker && lp.DockerContainer != "" {
			return execDockerShell(lp.DockerContainer)
		}

		// Non-Docker: open a raw TCP connection
		return execTCPConnect(port)
	},
}

func init() {
	attachCmd.Flags().StringVar(&attachShell, "shell", "", "Shell to use for Docker exec (default: auto-detect sh/bash)")
	attachCmd.Flags().String("ip", "", "Specify bind address when a port is bound to multiple IPs")
	addHostFlag(attachCmd, "Refused for a remote `host`: attach is a terminal on this machine, so ssh there and attach locally")
	rootCmd.AddCommand(attachCmd)
}

// detectContainerShell tries bash first, falls back to sh.
func detectContainerShell(container string) string {
	cmd := exec.Command("docker", "exec", container, "bash", "-c", "exit 0")
	if err := cmd.Run(); err == nil {
		return "/bin/bash"
	}
	return "/bin/sh"
}
