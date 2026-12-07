package cmd

import (
	"strings"
	"testing"
)

// TestPortCommandsRefuseANumberThatIsNotAPort: nothing can listen on 0 or
// 70000, so the commands say so before scanning, tailing or opening a browser.
func TestPortCommandsRefuseANumberThatIsNotAPort(t *testing.T) {
	cmds := map[string]func() error{
		"info":   func() error { return infoCmd.RunE(infoCmd, []string{"70000"}) },
		"logs":   func() error { return logsCmd.RunE(logsCmd, []string{"0"}) },
		"open":   func() error { return openCmd.RunE(openCmd, []string{"0"}) },
		"attach": func() error { return attachCmd.RunE(attachCmd, []string{"-1"}) },
	}
	for name, run := range cmds {
		t.Run(name, func(t *testing.T) {
			err := run()
			if err == nil || !strings.Contains(err.Error(), "invalid port") {
				t.Errorf("err = %v, want invalid port", err)
			}
		})
	}
}

func TestParsePort(t *testing.T) {
	for arg, ok := range map[string]bool{"1": true, "3000": true, "65535": true, "0": false, "65536": false, "-80": false, "web": false} {
		_, err := parsePort(arg)
		if (err == nil) != ok {
			t.Errorf("parsePort(%q) err = %v, want ok=%v", arg, err, ok)
		}
	}
}
