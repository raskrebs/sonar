package cmd

import (
	"fmt"
	"os/exec"
	"runtime"

	"github.com/raskrebs/sonar/internal/display"
	"github.com/spf13/cobra"
)

var openCmd = &cobra.Command{
	Use:   "open <port|service>",
	Short: "Open localhost:port in the default browser",
	Long: "Open localhost:port in the default browser.\n\n" +
		"A service name from the nearest sonar.yaml works in place of the port,\n" +
		"which is how a `port: auto` service is reached without looking it up.\n\n" +
		"Examples:\n" +
		"  sonar open 3000\n" +
		"  sonar open web",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completePortOrService,
	RunE: func(cmd *cobra.Command, args []string) error {
		port, err := resolvePort(cmd.Context(), args[0], false)
		if err != nil {
			return err
		}

		url := fmt.Sprintf("http://localhost:%d", port)

		var openCmd string
		switch runtime.GOOS {
		case "darwin":
			openCmd = "open"
		case "linux":
			openCmd = "xdg-open"
		case "windows":
			fmt.Printf("Opening %s\n", display.Underline(url))
			return exec.Command("cmd", "/c", "start", "", url).Start()
		default:
			return fmt.Errorf("unsupported platform: %s", runtime.GOOS)
		}

		fmt.Printf("Opening %s\n", display.Underline(url))
		return exec.Command(openCmd, url).Start()
	},
}

func init() {
	rootCmd.AddCommand(openCmd)
}
