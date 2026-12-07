package cmd

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/raskrebs/sonar/internal/daemon/rpc"
	"github.com/raskrebs/sonar/internal/groups"
)

// TestStartLinesLineUp: names of different lengths and four- and five-digit
// ports still put every URL and every pid in one column, as the README shows.
func TestStartLinesLineUp(t *testing.T) {
	cfg := &groups.Config{Services: []groups.Service{{Name: "db"}, {Name: "frontend"}, {Name: "api"}}}
	out := captureStdout(t, func() {
		width := nameWidth(cfg)
		printStartChunk(rpc.GroupsStartChunk{Service: "db", Port: 5432, PID: 41022}, width)
		printStartChunk(rpc.GroupsStartChunk{Service: "frontend", Port: 21409, PID: 41077}, width)
		printStartChunk(rpc.GroupsStartChunk{Service: "api", Skipped: true}, width)
	})
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines:\n%s", len(lines), out)
	}
	col := func(line, s string) int { return utf8.RuneCountInString(line[:strings.Index(line, s)]) }
	if a, b, c := col(lines[0], "http"), col(lines[1], "http"), col(lines[2], "already"); a != b || a != c {
		t.Errorf("URLs and reason not in one column (%d, %d, %d):\n%s", a, b, c, out)
	}
	if a, b := col(lines[0], "pid"), col(lines[1], "pid"); a != b {
		t.Errorf("pids not in one column (%d, %d):\n%s", a, b, out)
	}
}
