package config

import (
	"fmt"
	"reflect"
	"strings"
	"time"
)

// This file backs `sonar config get|set|unset`: dotted keys such as
// `daemon.idle_timeout`, checked against the Config struct so a typo is
// refused instead of being written and then silently ignored.

// SplitKey turns "daemon.idle_timeout" into its path. An empty segment
// ("daemon..x", ".x") is an error.
func SplitKey(key string) ([]string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, fmt.Errorf("a key is required, such as daemon.idle_timeout")
	}
	parts := strings.Split(key, ".")
	for _, p := range parts {
		if p == "" {
			return nil, fmt.Errorf("%q is not a valid key", key)
		}
	}
	return parts, nil
}

// KnownKey reports whether path names a setting this build understands,
// following the yaml tags of Config. A map (`services.9000`) accepts any key
// below it; a list or scalar ends the path.
func KnownKey(path []string) bool {
	t := reflect.TypeOf(Config{})
	for _, seg := range path {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		switch t.Kind() {
		case reflect.Struct:
			f, ok := fieldByYAMLTag(t, seg)
			if !ok {
				return false
			}
			t = f.Type
		case reflect.Map:
			t = t.Elem()
		default:
			return false
		}
	}
	return true
}

func fieldByYAMLTag(t reflect.Type, name string) (reflect.StructField, bool) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := strings.Split(f.Tag.Get("yaml"), ",")[0]
		if tag == name {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

// Lookup returns the value at path in a config map from Map, and whether it
// is set.
func Lookup(m map[string]any, path []string) (any, bool) {
	var cur any = m
	for _, seg := range path {
		node, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = node[seg]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// Patch builds the nested map config.Apply takes for one key: value nil
// removes it.
func Patch(path []string, value any) map[string]any {
	var v any = value
	for i := len(path) - 1; i > 0; i-- {
		v = map[string]any{path[i]: v}
	}
	return map[string]any{path[0]: v}
}

// Defaults is what a setting means when the file does not set it, for the
// settings whose default is a plain value worth printing.
var Defaults = map[string]string{
	"daemon.idle_timeout":   shortDuration(DefaultIdleTimeout),
	"daemon.log_level":      "info",
	"daemon.stats_interval": shortDuration(DefaultStatsInterval),
	"daemon.scan_interval":  shortDuration(DefaultScanInterval),
	"claims.ttl":            shortDuration(DefaultClaimTTL),
	"share.relay":           DefaultRelay,
}

// shortDuration prints a duration the way the config file spells one: "30m"
// and "24h" rather than Go's "30m0s" and "24h0m0s".
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// ReadAtStartup reports whether the daemon only reads key when it starts, so
// a change needs `sonar daemon restart`.
func ReadAtStartup(path []string) bool {
	if len(path) == 0 {
		return false
	}
	switch path[0] {
	case "daemon", "claims", "share", "remote":
		return true
	}
	return false
}
