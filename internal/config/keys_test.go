package config

import (
	"testing"
	"time"
)

func TestKnownKey(t *testing.T) {
	for key, want := range map[string]bool{
		"daemon":              true,
		"daemon.idle_timeout": true,
		"daemon.idle_timout":  false,
		"share.relay":         true,
		"services.9000":       true,
		"list.columns":        true,
		"list.columns.x":      false,
		"nope":                false,
	} {
		path, err := SplitKey(key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if got := KnownKey(path); got != want {
			t.Errorf("KnownKey(%s) = %v, want %v", key, got, want)
		}
	}
	if _, err := SplitKey("daemon..x"); err == nil {
		t.Error("an empty segment was accepted")
	}
}

// The printed defaults must be the ones the code actually falls back to.
func TestDefaultsMatchTheResolvers(t *testing.T) {
	parse := func(k string) time.Duration {
		d, err := time.ParseDuration(Defaults[k])
		if err != nil {
			t.Fatalf("%s default %q: %v", k, Defaults[k], err)
		}
		return d
	}
	if parse("daemon.idle_timeout") != DefaultIdleTimeout {
		t.Error("daemon.idle_timeout default drifted from DefaultIdleTimeout")
	}
	if parse("claims.ttl") != DefaultClaimTTL {
		t.Error("claims.ttl default drifted from DefaultClaimTTL")
	}
	if parse("daemon.stats_interval") != DefaultStatsInterval || parse("daemon.scan_interval") != DefaultScanInterval {
		t.Error("an interval default drifted")
	}
}

func TestShortDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Minute:       "30m",
		24 * time.Hour:         "24h",
		90 * time.Minute:       "1h30m",
		time.Second:            "1s",
		250 * time.Millisecond: "250ms",
	} {
		if got := shortDuration(d); got != want {
			t.Errorf("shortDuration(%s) = %q, want %q", d, got, want)
		}
	}
}
