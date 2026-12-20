package cmd

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/raskrebs/sonar/internal/config"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var configForce bool

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Manage the sonar config file",
}

var configPathCmd = &cobra.Command{
	Use:   "path",
	Short: "Print the config file path",
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Println(config.Path())
		return nil
	},
}

var configInitCmd = &cobra.Command{
	Use:   "init",
	Short: "Write a starter config file",
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := runConfigInit(configForce); err != nil {
			return err
		}
		fmt.Printf("wrote %s\n", config.Path())
		return nil
	},
}

var configEditCmd = &cobra.Command{
	Use:   "edit",
	Short: "Open the config file in $EDITOR",
	RunE: func(cmd *cobra.Command, args []string) error {
		return runConfigEdit()
	},
}

var configGetCmd = &cobra.Command{
	Use:   "get [key]",
	Short: "Print a setting, or the whole config file",
	Long: `Print one setting by its dotted key, or the whole config file with no key.

A setting the file does not set prints its built-in default where it has one.

Examples:
  sonar config get daemon.idle_timeout
  sonar config get list`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		key := ""
		if len(args) == 1 {
			key = args[0]
		}
		return runConfigGet(cmd.OutOrStdout(), cmd.ErrOrStderr(), key)
	},
}

var configSetCmd = &cobra.Command{
	Use:   "set <key> <value>",
	Short: "Change a setting in the config file",
	Long: `Write one setting to the config file. The value is read as YAML, so
'0', 'false', '30m' and '[port, pid]' all mean what they look like.

The whole file is validated first: a value sonar would reject is refused and
nothing is written. The previous file is kept at config.yaml.bak.

Examples:
  sonar config set daemon.idle_timeout 2h     # stop after 2h with nothing to do
  sonar config set daemon.idle_timeout 0      # never stop on its own
  sonar config set list.sort name`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runConfigSet(cmd.OutOrStdout(), args[0], args[1])
	},
}

var configUnsetCmd = &cobra.Command{
	Use:   "unset <key>",
	Short: "Remove a setting, so its default applies again",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runConfigUnset(cmd.OutOrStdout(), args[0])
	},
}

func init() {
	configInitCmd.Flags().BoolVar(&configForce, "force", false, "Overwrite an existing config file")
	configCmd.AddCommand(configPathCmd, configInitCmd, configEditCmd, configGetCmd, configSetCmd, configUnsetCmd)
	rootCmd.AddCommand(configCmd)
}

func runConfigInit(force bool) error {
	return config.WriteTemplate(force)
}

func runConfigEdit() error {
	// Ensure a file exists so the editor opens something real.
	if _, err := os.Stat(config.Path()); os.IsNotExist(err) {
		if err := config.WriteTemplate(false); err != nil {
			return err
		}
	}
	editor := resolveEditor()
	if editor == "" {
		return fmt.Errorf("no editor found: set $EDITOR (or $VISUAL)")
	}
	c := exec.Command(editor, config.Path())
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}

func resolveEditor() string {
	if e := os.Getenv("EDITOR"); e != "" {
		return e
	}
	if e := os.Getenv("VISUAL"); e != "" {
		return e
	}
	if runtime.GOOS == "windows" {
		return "notepad"
	}
	if _, err := exec.LookPath("vi"); err == nil {
		return "vi"
	}
	return ""
}

// knownPath splits key and refuses one this build has no setting for, so a
// typo is caught instead of written and then ignored on every load.
func knownPath(key string) ([]string, error) {
	path, err := config.SplitKey(key)
	if err != nil {
		return nil, err
	}
	if !config.KnownKey(path) {
		return nil, fmt.Errorf("unknown setting %q\nhint: `sonar config init` writes a commented file listing every setting", key)
	}
	return path, nil
}

func runConfigGet(out, errOut io.Writer, key string) error {
	m, err := config.Map()
	if err != nil {
		return err
	}
	if key == "" {
		if len(m) == 0 {
			fmt.Fprintf(errOut, "%s sets nothing; every setting is at its default\n", config.Path())
			return nil
		}
		return printYAML(out, m)
	}
	path, err := knownPath(key)
	if err != nil {
		return err
	}
	v, ok := config.Lookup(m, path)
	if !ok || v == nil {
		// An explicit null loads exactly like a missing key.
		if def, has := config.Defaults[strings.Join(path, ".")]; has {
			fmt.Fprintln(out, def)
			fmt.Fprintf(errOut, "(not set in %s; this is the default)\n", config.Path())
			return nil
		}
		return fmt.Errorf("%s is not set in %s", key, config.Path())
	}
	switch v.(type) {
	case map[string]any, []any:
		return printYAML(out, v)
	default:
		fmt.Fprintln(out, v)
		return nil
	}
}

func runConfigSet(out io.Writer, key, raw string) error {
	path, err := knownPath(key)
	if err != nil {
		return err
	}
	var value any
	if err := yaml.Unmarshal([]byte(raw), &value); err != nil {
		return fmt.Errorf("could not read %q as a value: %w", raw, err)
	}
	if value == nil {
		return fmt.Errorf("an empty value would remove %s; use `sonar config unset %s`", key, key)
	}
	if _, err := config.Apply(config.Patch(path, value)); err != nil {
		return fmt.Errorf("refused: %w\nthe config was left as it was", err)
	}
	fmt.Fprintf(out, "%s = %s\n", key, strings.TrimSpace(raw))
	printRestartHint(out, path)
	return nil
}

func runConfigUnset(out io.Writer, key string) error {
	path, err := knownPath(key)
	if err != nil {
		return err
	}
	m, err := config.Map()
	if err != nil {
		return err
	}
	if _, ok := config.Lookup(m, path); !ok {
		fmt.Fprintf(out, "%s was not set\n", key)
		return nil
	}
	// Remove the key, then any section it leaves empty, so unsetting the
	// last daemon setting does not leave `daemon: {}` behind.
	cut := path
	for len(cut) > 1 {
		parent, _ := config.Lookup(m, cut[:len(cut)-1])
		if sub, ok := parent.(map[string]any); !ok || len(sub) > 1 {
			break
		}
		cut = cut[:len(cut)-1]
	}
	if _, err := config.Apply(config.Patch(cut, nil)); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s unset\n", key)
	printRestartHint(out, path)
	return nil
}

func printRestartHint(out io.Writer, path []string) {
	if config.ReadAtStartup(path) {
		fmt.Fprintln(out, "the daemon reads this when it starts: run `sonar daemon restart` to apply it (live shares end with the restart)")
	}
}

func printYAML(out io.Writer, v any) error {
	body, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	_, err = out.Write(body)
	return err
}
