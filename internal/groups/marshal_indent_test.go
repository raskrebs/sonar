package groups

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFirstEditKeepsTheLinesInitWrote: a file `sonar init` wrote and a later
// `sonar groups add` agree on indentation, so the edit's diff is the new
// service and nothing else.
func TestFirstEditKeepsTheLinesInitWrote(t *testing.T) {
	cfg := &Config{Name: "demo", Services: []Service{
		{Name: "api", Cmd: "uv run api", Port: 8000, DependsOn: []string{"db"}},
		{Name: "db", Cmd: "docker compose up db", Port: 5432},
	}}
	data, err := Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), ConfigName)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	edited, _, err := RenderEdit(path, ConfigEdit{Add: []ServiceAdd{{Name: "web", Port: 5173}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(edited), strings.TrimSuffix(string(data), "\n")) {
		t.Errorf("the edit rewrote lines init wrote.\ninit:\n%s\nafter add:\n%s", data, edited)
	}
}
