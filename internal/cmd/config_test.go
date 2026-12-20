package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/raskrebs/sonar/internal/config"
	"github.com/raskrebs/sonar/internal/display"
)

func TestEffectiveString(t *testing.T) {
	// Flag explicitly set wins over config.
	if got := effectiveString(true, "pid", "name"); got != "pid" {
		t.Errorf("changed flag should win, got %q", got)
	}
	// Flag unchanged, config provides value.
	if got := effectiveString(false, "port", "name"); got != "name" {
		t.Errorf("config should win when flag unchanged, got %q", got)
	}
	// Flag unchanged, no config value -> keep flag default.
	if got := effectiveString(false, "port", ""); got != "port" {
		t.Errorf("default should win when no config, got %q", got)
	}
}

func TestEffectiveBool(t *testing.T) {
	tru := true
	fls := false
	if got := effectiveBool(true, true, &fls); got != true {
		t.Error("changed flag should win over config")
	}
	if got := effectiveBool(false, false, &tru); got != true {
		t.Error("config should win when flag unchanged")
	}
	if got := effectiveBool(false, false, nil); got != false {
		t.Error("default should win when config nil")
	}
}

func TestConfigInitWritesTemplate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := runConfigInit(false); err != nil {
		t.Fatalf("runConfigInit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "sonar", "config.yaml")); err != nil {
		t.Errorf("config file not created: %v", err)
	}
	// Second call without force must fail.
	if err := runConfigInit(false); err == nil {
		t.Error("expected error on overwrite without force")
	}
	// With force it succeeds.
	if err := runConfigInit(true); err != nil {
		t.Errorf("force should overwrite: %v", err)
	}
}

func TestEffectiveColumns(t *testing.T) {
	// --all-columns wins.
	if got := effectiveColumns(true, "", false, []string{"port"}); !reflect.DeepEqual(got, display.AllColumns) {
		t.Errorf("all-columns should win, got %v", got)
	}
	// --columns flag wins over config.
	if got := effectiveColumns(false, "pid,url", false, []string{"port"}); !reflect.DeepEqual(got, []string{"pid", "url"}) {
		t.Errorf("columns flag should win, got %v", got)
	}
	// config columns used when no flags, no stats.
	if got := effectiveColumns(false, "", false, []string{"port", "pid"}); !reflect.DeepEqual(got, []string{"port", "pid"}) {
		t.Errorf("config columns should be used, got %v", got)
	}
	// no flags, no config, no stats -> nil (RenderTable uses its defaults).
	if got := effectiveColumns(false, "", false, nil); got != nil {
		t.Errorf("expected nil, got %v", got)
	}
	// stats with config base appends stats columns to config columns.
	got := effectiveColumns(false, "", true, []string{"port"})
	want := []string{"port", "cpu", "mem", "state", "uptime", "connections"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stats+config columns = %v, want %v", got, want)
	}
}

func TestConfigSetGetUnsetIdleTimeout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var out, errOut bytes.Buffer

	// Unset: the default is printed, and said to be the default.
	if err := runConfigGet(&out, &errOut, "daemon.idle_timeout"); err != nil {
		t.Fatalf("get before set: %v", err)
	}
	if strings.TrimSpace(out.String()) != "30m" || !strings.Contains(errOut.String(), "default") {
		t.Fatalf("get before set = %q / %q, want 30m and a default note", out.String(), errOut.String())
	}

	out.Reset()
	if err := runConfigSet(&out, "daemon.idle_timeout", "0"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if !strings.Contains(out.String(), "sonar daemon restart") {
		t.Errorf("set did not say the daemon needs a restart: %q", out.String())
	}
	cfg, warnings := config.Load()
	if len(warnings) > 0 {
		t.Fatalf("the written file does not load cleanly: %v", warnings)
	}
	if got := cfg.Daemon.ResolvedIdleTimeout(); got != 0 {
		t.Fatalf("idle timeout after `set 0` = %s, want 0 (never)", got)
	}

	out.Reset()
	if err := runConfigSet(&out, "daemon.idle_timeout", "2h"); err != nil {
		t.Fatalf("set 2h: %v", err)
	}
	out.Reset()
	errOut.Reset()
	if err := runConfigGet(&out, &errOut, "daemon.idle_timeout"); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "2h" || errOut.Len() != 0 {
		t.Fatalf("get after set = %q / %q, want 2h with no default note", out.String(), errOut.String())
	}

	out.Reset()
	if err := runConfigUnset(&out, "daemon.idle_timeout"); err != nil {
		t.Fatalf("unset: %v", err)
	}
	cfg, _ = config.Load()
	if got := cfg.Daemon.ResolvedIdleTimeout(); got != config.DefaultIdleTimeout {
		t.Fatalf("idle timeout after unset = %s, want the default", got)
	}
}

func TestConfigSetRefusesBadInput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var out bytes.Buffer

	if err := runConfigSet(&out, "daemon.idle_timout", "1h"); err == nil || !strings.Contains(err.Error(), "unknown setting") {
		t.Errorf("a misspelled key was accepted: %v", err)
	}
	if err := runConfigSet(&out, "daemon.idle_timeout", "soon"); err == nil {
		t.Error("an unparsable duration was accepted")
	}
	if _, err := os.Stat(config.Path()); !os.IsNotExist(err) {
		t.Errorf("a refused set still wrote %s", config.Path())
	}

	// A known map accepts any key below it.
	if err := runConfigSet(&out, "services.9000", "php-fpm"); err != nil {
		t.Fatalf("set services.9000: %v", err)
	}
	cfg, warnings := config.Load()
	if len(warnings) > 0 || cfg.Services[9000] != "php-fpm" {
		t.Fatalf("services = %v, warnings %v", cfg.Services, warnings)
	}
}

// An explicit null loads like a missing key, so get shows the default rather
// than "<nil>".
func TestConfigGetOfANullShowsTheDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Dir(config.Path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.Path(), []byte("daemon:\n  idle_timeout: null\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := runConfigGet(&out, &errOut, "daemon.idle_timeout"); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "30m" {
		t.Fatalf("get of a null = %q, want the 30m default", out.String())
	}
}

func TestConfigSetRemoteSaysToRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var out bytes.Buffer
	if err := runConfigSet(&out, "remote.hosts", "[{name: hetzner, target: deploy@example.com}]"); err != nil {
		t.Fatalf("set remote.hosts: %v", err)
	}
	if !strings.Contains(out.String(), "sonar daemon restart") {
		t.Errorf("no restart hint for remote.hosts: %q", out.String())
	}
}
