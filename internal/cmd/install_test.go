package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/raskrebs/sonar/internal/install"
)

func TestSelectedInstallClient(t *testing.T) {
	cases := []struct {
		name    string
		claude  bool
		cursor  bool
		codex   bool
		generic bool
		want    string
		wantErr string
	}{
		{name: "claude", claude: true, want: "claude-code"},
		{name: "cursor", cursor: true, want: "cursor"},
		{name: "codex", codex: true, want: "codex"},
		{name: "generic", generic: true, want: "generic"},
		{name: "none", wantErr: "pick one"},
		{name: "two", claude: true, cursor: true, wantErr: "only one"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectedInstallClient(tc.claude, tc.cursor, tc.codex, tc.generic)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("got %q, want error containing %q", got, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error = %v, want it to contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInstallCommandIsRegistered(t *testing.T) {
	var found bool
	for _, c := range rootCmd.Commands() {
		if c.Name() != "install" {
			continue
		}
		found = true
		var hasMCP bool
		for _, sub := range c.Commands() {
			if sub.Name() == "mcp" {
				hasMCP = true
			}
		}
		if !hasMCP {
			t.Error("install command has no mcp subcommand")
		}
		mcp, _, err := c.Find([]string{"mcp"})
		if err != nil {
			t.Fatalf("finding install mcp: %v", err)
		}
		for _, flag := range []string{"claude-code", "cursor", "codex", "generic", "scope", "print", "uninstall", "force"} {
			if mcp.Flags().Lookup(flag) == nil {
				t.Errorf("install mcp is missing flag --%s", flag)
			}
		}
		// The MCP-only client flags must not leak to sibling subcommands,
		// which would accept and then ignore them.
		skills, _, err := c.Find([]string{"skills"})
		if err != nil {
			t.Fatalf("finding install skills: %v", err)
		}
		for _, flag := range []string{"cursor", "codex", "generic"} {
			if skills.InheritedFlags().Lookup(flag) != nil {
				t.Errorf("install skills inherits MCP-only flag --%s", flag)
			}
		}
	}
	if !found {
		t.Fatal("install command is not registered on rootCmd")
	}
}

// TestPrintSkillCarriesTheGuide: --print shows everything the install writes,
// the guide under a line naming where it goes.
func TestPrintSkillCarriesTheGuide(t *testing.T) {
	var b strings.Builder
	printSkill(&b)
	out := b.String()
	if !strings.HasPrefix(out, install.SkillContent()) {
		t.Error("--print must start with SKILL.md as installed")
	}
	if !strings.Contains(out, skillGuideRel) || !strings.HasSuffix(out, install.ReferenceContent()) {
		t.Errorf("--print must end with the guide under its path:\n%.300s", out[len(install.SkillContent()):])
	}
	if want := filepath.Join("x", filepath.FromSlash(skillGuideRel)); install.ReferencePath(filepath.Join("x", "SKILL.md")) != want {
		t.Errorf("skillGuideRel %q does not match install.ReferencePath", skillGuideRel)
	}
}

// TestSkillInstalledIgnoresAStaleSkill: the prompt points at the skill only
// when it is this sonar's, guide included.
func TestSkillInstalledIgnoresAStaleSkill(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	path := install.SkillPath(install.ScopeUser, home, root)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(install.SkillContent()), 0o644); err != nil {
		t.Fatal(err)
	}
	if skillInstalled(root, home) {
		t.Error("a skill without its guide is stale, not installed")
	}
	if _, err := install.InstallSkill(path, false); err != nil {
		t.Fatal(err)
	}
	if !skillInstalled(root, home) {
		t.Error("the current skill is installed")
	}
}
