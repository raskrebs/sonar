package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/raskrebs/sonar/internal/groups"
	"github.com/spf13/cobra"
)

// splitFor runs splitAgentArgs the way cobra would: ArgsLenAtDash is only set
// while a command is executing, so the parse has to go through one.
func splitFor(t *testing.T, flag string, argv ...string) (string, []string, error) {
	t.Helper()
	initAgentFlag = flag
	t.Cleanup(func() { initAgentFlag = "" })

	var (
		name  string
		extra []string
		err   error
	)
	c := &cobra.Command{
		Use:  "init",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			name, extra, err = splitAgentArgs(cmd, args)
			return nil
		},
	}
	c.SetArgs(argv)
	c.SetOut(io.Discard)
	c.SetErr(io.Discard)
	if execErr := c.Execute(); execErr != nil {
		t.Fatalf("executing the test command: %v", execErr)
	}
	return name, extra, err
}

func TestSplitAgentArgs(t *testing.T) {
	t.Run("a bare name picks the agent", func(t *testing.T) {
		name, extra, err := splitFor(t, "auto", "claude")
		if err != nil || name != "claude" || len(extra) != 0 {
			t.Fatalf("= %q, %v, %v", name, extra, err)
		}
	})

	t.Run("the flag's own value is kept", func(t *testing.T) {
		name, _, err := splitFor(t, "codex")
		if err != nil || name != "codex" {
			t.Fatalf("= %q, %v", name, err)
		}
	})

	t.Run("everything after -- is the agent's", func(t *testing.T) {
		name, extra, err := splitFor(t, "auto", "claude", "--", "--allow-dangerously-skip-permissions")
		if err != nil || name != "claude" || strings.Join(extra, " ") != "--allow-dangerously-skip-permissions" {
			t.Fatalf("= %q, %v, %v", name, extra, err)
		}
	})

	t.Run("pass-through without a name", func(t *testing.T) {
		name, extra, err := splitFor(t, "auto", "--", "--model", "opus")
		if err != nil || name != "auto" || strings.Join(extra, " ") != "--model opus" {
			t.Fatalf("= %q, %v, %v", name, extra, err)
		}
	})

	t.Run("two names is a question, not a guess", func(t *testing.T) {
		if _, _, err := splitFor(t, "auto", "claude", "codex"); err == nil ||
			!strings.Contains(err.Error(), "name one agent") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("named twice", func(t *testing.T) {
		if _, _, err := splitFor(t, "codex", "claude"); err == nil ||
			!strings.Contains(err.Error(), "named twice") {
			t.Fatalf("err = %v", err)
		}
	})
}

// TestInitAgentPrintsThePromptWithSeveralAgentsAndNoTerminal: with nobody
// watching nothing is started, so several installed agents are no reason to
// refuse — the desktop app reads the prompt exactly this way.
func TestInitAgentPrintsThePromptWithSeveralAgentsAndNoTerminal(t *testing.T) {
	bin := t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)

	root := t.TempDir()
	cfg := &groups.Config{Name: "shop", Dir: root, Path: filepath.Join(root, groups.ConfigName)}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = stdout })
	// The prompt is larger than a pipe buffer, so it is drained while it is
	// written rather than after.
	drained := make(chan []byte)
	go func() {
		b, _ := io.ReadAll(r)
		r.Close()
		drained <- b
	}()
	runErr := runInitAgent(&cobra.Command{}, root, cfg, nil, "", nil)
	os.Stdout = stdout
	w.Close()
	out := <-drained

	if runErr != nil {
		t.Fatalf("runInitAgent: %v", runErr)
	}
	if !strings.HasPrefix(string(out), "Write a `sonar.yaml` for this project.") {
		t.Errorf("stdout does not start with the prompt:\n%.200s", out)
	}
}
