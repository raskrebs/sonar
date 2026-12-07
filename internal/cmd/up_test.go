package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/raskrebs/sonar/internal/groups"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// chdir moves into dir for the duration of a test.
func chdir(t *testing.T, dir string) {
	t.Helper()
	was, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(was) })
}

// TestUpParamsUsesTheConfigInTheWorkingDirectory: with no argument, `sonar up`
// starts the project you are standing in.
func TestUpParamsUsesTheConfigInTheWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, groups.ConfigName),
		[]byte("name: demo\nservices:\n  - name: api\n    cmd: uv run api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, dir)

	upOnly = nil
	params, _, err := upParams(nil)
	if err != nil {
		t.Fatalf("upParams: %v", err)
	}
	if params.Name != nil {
		t.Errorf("name = %v, want nil when the group comes from the cwd", params.Name)
	}
	if params.ConfigPath == nil || filepath.Base(*params.ConfigPath) != groups.ConfigName {
		t.Fatalf("config_path = %v", params.ConfigPath)
	}
}

// TestUpParamsPassesTheGroupName straight through, so the daemon resolves it
// against every config it knows and not only the one under the cwd.
func TestUpParamsPassesTheGroupName(t *testing.T) {
	upOnly = []string{"api", "db"}
	t.Cleanup(func() { upOnly = nil })

	params, _, err := upParams([]string{"  storefront "})
	if err != nil {
		t.Fatalf("upParams: %v", err)
	}
	if params.Name == nil || *params.Name != "storefront" {
		t.Fatalf("name = %v, want storefront", params.Name)
	}
	if params.ConfigPath != nil {
		t.Errorf("config_path = %v, want nil when a group is named", params.ConfigPath)
	}
	if len(params.Only) != 2 || params.Only[0] != "api" {
		t.Errorf("only = %v", params.Only)
	}
}

// TestUpParamsWithoutAConfig says what to do next rather than just failing.
func TestUpParamsWithoutAConfig(t *testing.T) {
	chdir(t, t.TempDir())
	upOnly = nil

	_, _, err := upParams(nil)
	if err == nil {
		t.Fatal("expected an error with no .sonar.yaml anywhere")
	}
	if !strings.Contains(err.Error(), "sonar init") {
		t.Errorf("error should say how to make one: %v", err)
	}
}

// TestUpParamsReportsABrokenConfig instead of pretending there is none: the
// two problems have completely different fixes.
func TestUpParamsReportsABrokenConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, groups.ConfigName),
		[]byte("name: two words\nservices:\n  - name: api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	chdir(t, dir)
	upOnly = nil

	_, _, err := upParams(nil)
	if err == nil {
		t.Fatal("expected an error for an invalid config")
	}
	if !strings.Contains(err.Error(), "cannot be used") || !strings.Contains(err.Error(), "whitespace") {
		t.Errorf("error = %v, want it to name the validation problem", err)
	}
}

// TestWaitTimeoutFlag: --wait-timeout is sent only when given, so the
// daemon's default applies otherwise; 0 means do not wait for a service's own
// port, and a negative value is refused here rather than by the daemon.
func TestWaitTimeoutFlag(t *testing.T) {
	cases := []struct {
		args    []string
		want    *int64
		wantErr bool
	}{
		{args: nil, want: nil},
		{args: []string{"--wait-timeout", "0"}, want: ptr(int64(0))},
		{args: []string{"--wait-timeout", "2m"}, want: ptr(int64(120000))},
		{args: []string{"--wait-timeout", "500us"}, want: ptr(int64(1))},
		{args: []string{"--wait-timeout", "-1s"}, wantErr: true},
	}
	for _, tc := range cases {
		fs := pflag.NewFlagSet("up", pflag.ContinueOnError)
		addWaitTimeoutFlag(fs)
		if err := fs.Parse(tc.args); err != nil {
			t.Fatalf("%v: parse: %v", tc.args, err)
		}
		got, err := waitTimeoutParam(fs)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%v: want an error", tc.args)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("%v: wait_timeout_ms = %v, want %v", tc.args, deref64(got), deref64(tc.want))
		}
	}
	for _, c := range []*cobra.Command{upCmd, startCmd} {
		if c.Flags().Lookup("wait-timeout") == nil {
			t.Errorf("`sonar %s` has no --wait-timeout", c.Name())
		}
	}
}

func ptr[T any](v T) *T { return &v }

func deref64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// TestUpParamsStartsAProjectOutsideHome: a checkout under /workspaces or /srv
// is the user's own, and the daemon refuses it unless the CLI says so.
func TestUpParamsStartsAProjectOutsideHome(t *testing.T) {
	params, _, err := upParams([]string{"storefront"})
	if err != nil {
		t.Fatalf("upParams: %v", err)
	}
	if !params.AllowOutsideHome {
		t.Error("allow_outside_home = false, want true: sonar up refuses a project outside $HOME")
	}
}
