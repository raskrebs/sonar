package groups

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/raskrebs/sonar/internal/state"
)

// renameWorld is a project with a main checkout and a worktree, both running,
// plus an unrelated repository called "store", resolved and built the way the
// daemon publishes them.
func renameWorld(t *testing.T, withConfig bool) (checkouts, *Index, []state.Group) {
	t.Helper()
	c := newCheckouts(t, "shop", "feat")
	if withConfig {
		writeFile(t, filepath.Join(c.main, ConfigName), "# the shop\nname: shop\nports: [8000]\n")
		writeFile(t, filepath.Join(c.wt, ConfigName), "name: shop\nports: [8000]\n")
	}
	other := mkdir(t, filepath.Dir(c.main), "store")
	mkdir(t, other, ".git")

	x := NewIndex()
	for _, dir := range []string{c.main, c.wt, other} {
		x.Observe(dir)
	}
	pp := Resolve([]state.Port{
		nativePort(8000, c.main), nativePort(8001, c.wt), nativePort(9000, other),
	}, fakePins{7000: "pinned"}, fakeRuns{7100: {group: "started", name: "job"}}, x)
	pp = append(pp, Resolve([]state.Port{nativePort(7000, c.main), nativePort(7100, c.main)},
		fakePins{7000: "pinned"}, fakeRuns{7100: {group: "started", name: "job"}}, x)...)
	return c, x, Groups(pp, x)
}

func renameKind(err error) (RenameErrorKind, bool) {
	var re *RenameError
	if errors.As(err, &re) {
		return re.Kind, true
	}
	return 0, false
}

func TestPlanRenameFileProject(t *testing.T) {
	c, x, gg := renameWorld(t, true)

	// Named from the worktree: the rename is still the project's.
	plan, err := PlanRename(gg, x, "shop@feat", "market")
	if err != nil {
		t.Fatalf("PlanRename: %v", err)
	}
	if plan.ConfigPath != filepath.Join(c.main, ConfigName) {
		t.Errorf("config path = %q, want the main checkout's file", plan.ConfigPath)
	}
	if plan.Main != c.main || plan.Project != "market" {
		t.Errorf("plan = %+v", plan)
	}
	if len(plan.Renames) != 2 || plan.Renames["shop"] != "market" || plan.Renames["shop@feat"] != "market@feat" {
		t.Errorf("renames = %v", plan.Renames)
	}
}

func TestPlanRenameAutoProject(t *testing.T) {
	c, x, gg := renameWorld(t, false)
	plan, err := PlanRename(gg, x, "shop", "market")
	if err != nil {
		t.Fatalf("PlanRename: %v", err)
	}
	if plan.ConfigPath != "" || plan.Main != c.main {
		t.Errorf("plan = %+v, want an alias of the main checkout", plan)
	}
	if plan.Renames["shop"] != "market" || plan.Renames["shop@feat"] != "market@feat" {
		t.Errorf("renames = %v", plan.Renames)
	}

	// Applied as an alias, the resolver agrees with the plan.
	x.SetAliases(map[string]string{plan.Main: plan.Project})
	pp := Resolve([]state.Port{nativePort(8000, c.main), nativePort(8001, c.wt)}, NoPins{}, NoRuns{}, x)
	if deref(pp[0].Group) != "market" || deref(pp[1].Group) != "market@feat" {
		t.Errorf("after the alias: %q, %q", deref(pp[0].Group), deref(pp[1].Group))
	}
}

func TestPlanRenameRefusals(t *testing.T) {
	_, x, gg := renameWorld(t, false)

	tests := []struct {
		name, from, to string
		want           RenameErrorKind
	}{
		{"unknown group", "nope", "market", RenameNotFound},
		{"collides with another project", "shop", "store", RenameConflict},
		{"a manual group", "pinned", "market", RenameRefused},
		{"a run's --group", "started", "market", RenameRefused},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := PlanRename(gg, x, tt.from, tt.to)
			kind, ok := renameKind(err)
			if !ok || kind != tt.want {
				t.Fatalf("err = %v, want kind %d", err, tt.want)
			}
		})
	}

	// Renaming to the current name is a no-op, not a conflict with itself.
	plan, err := PlanRename(gg, x, "shop@feat", "shop")
	if err != nil || len(plan.Renames) != 0 {
		t.Fatalf("same name = %+v, %v", plan, err)
	}
}

func TestPlanRenameConflictsOnAWorktreeName(t *testing.T) {
	_, x, gg := renameWorld(t, false)
	gg = append(gg, state.Group{Name: "market@feat", Source: state.SourceManual})
	if _, err := PlanRename(gg, x, "shop", "market"); err == nil {
		t.Fatal("renaming onto an existing <project>@<worktree> succeeded")
	} else if kind, _ := renameKind(err); kind != RenameConflict {
		t.Fatalf("err = %v, want a conflict", err)
	}
}

func TestPlanRenameConfigOutsideACheckout(t *testing.T) {
	dir := mkdir(t, tempTree(t), "loose")
	writeFile(t, filepath.Join(dir, ConfigName), "name: loose\nports: [8000]\n")
	x := NewIndex()
	x.Observe(dir)
	gg := Groups(nil, x)

	plan, err := PlanRename(gg, x, "loose", "tidy")
	if err != nil {
		t.Fatalf("PlanRename: %v", err)
	}
	if plan.ConfigPath != filepath.Join(dir, ConfigName) || plan.Main != "" || plan.Renames["loose"] != "tidy" {
		t.Fatalf("plan = %+v", plan)
	}
}

func TestPlanRenameNestedProject(t *testing.T) {
	c := newCheckouts(t, "shop", "feat")
	mainAPI, wtAPI := mkdir(t, c.main, "packages", "api"), mkdir(t, c.wt, "packages", "api")
	writeFile(t, filepath.Join(mainAPI, ConfigName), "name: api\nports: [8000]\n")
	writeFile(t, filepath.Join(wtAPI, ConfigName), "name: old-api\nports: [8000]\n")
	wtNew := mkdir(t, c.wt, "packages", "new")
	writeFile(t, filepath.Join(wtNew, ConfigName), "name: new\nports: [8100]\n")
	x := NewIndex()
	x.Observe(wtAPI)
	x.Observe(wtNew)
	gg := Groups(nil, x)

	// Either checkout names the project, and both groups move.
	for _, from := range []string{"api", "api@feat"} {
		plan, err := PlanRename(gg, x, from, "backend")
		if err != nil {
			t.Fatalf("PlanRename(%s): %v", from, err)
		}
		if plan.ConfigPath != filepath.Join(mainAPI, ConfigName) || plan.Main != "" {
			t.Errorf("%s: plan = %+v, want the main checkout's nested file", from, plan)
		}
		if len(plan.Renames) != 2 || plan.Renames["api"] != "backend" || plan.Renames["api@feat"] != "backend@feat" {
			t.Errorf("%s: renames = %v", from, plan.Renames)
		}
	}

	// A package only the worktree has is named by the worktree's file.
	plan, err := PlanRename(gg, x, "new@feat", "fresh")
	if err != nil {
		t.Fatalf("PlanRename(new@feat): %v", err)
	}
	if plan.ConfigPath != filepath.Join(wtNew, ConfigName) || len(plan.Renames) != 1 || plan.Renames["new@feat"] != "fresh@feat" {
		t.Errorf("plan = %+v", plan)
	}

	// Written to that file, the resolver agrees with the plan.
	if _, err := SetConfigName(filepath.Join(mainAPI, ConfigName), "backend"); err != nil {
		t.Fatal(err)
	}
	if err := x.LoadFile(filepath.Join(mainAPI, ConfigName)); err != nil {
		t.Fatal(err)
	}
	if g, _ := resolveOneAt(t, x, nativePort(8000, wtAPI)); g != "backend@feat" {
		t.Errorf("after the rename = %q, want backend@feat", g)
	}

	// The same name again is a no-op.
	if plan, err := PlanRename(Groups(nil, x), x, "backend@feat", "backend"); err != nil || len(plan.Renames) != 0 {
		t.Errorf("same name = %+v, %v", plan, err)
	}
}

func TestValidProjectName(t *testing.T) {
	for _, name := range []string{"", "a@b", "a/b", `a\b`, "a b", "tab\tname"} {
		if ValidProjectName(name) == nil {
			t.Errorf("ValidProjectName(%q) accepted it", name)
		}
	}
	for _, name := range []string{"shop", "my-app", "app_2.0"} {
		if err := ValidProjectName(name); err != nil {
			t.Errorf("ValidProjectName(%q) = %v", name, err)
		}
	}
}

func TestSetConfigNameKeepsTheFile(t *testing.T) {
	dir := tempTree(t)
	path := filepath.Join(dir, ConfigName)
	writeFile(t, path, "# the shop\nname: shop # short\nservices:\n  # first\n  - name: api\n    port: 8000\n")

	cfg, err := SetConfigName(path, "market")
	if err != nil {
		t.Fatalf("SetConfigName: %v", err)
	}
	if cfg.Name != "market" {
		t.Errorf("config name = %q", cfg.Name)
	}
	data, _ := os.ReadFile(path)
	got := string(data)
	for _, want := range []string{"# the shop", "name: market # short", "# first", "port: 8000"} {
		if !strings.Contains(got, want) {
			t.Errorf("file lost %q:\n%s", want, got)
		}
	}

	// A file with no name: key gets one, at the top.
	bare := filepath.Join(tempTree(t), ConfigName)
	writeFile(t, bare, "services:\n  - name: api\n")
	if _, err := SetConfigName(bare, "market"); err != nil {
		t.Fatalf("SetConfigName without a name key: %v", err)
	}
	data, _ = os.ReadFile(bare)
	if !strings.HasPrefix(string(data), "name: market\n") {
		t.Errorf("name not inserted first:\n%s", data)
	}

	// A name that does not validate leaves the file alone.
	before, _ := os.ReadFile(path)
	if _, err := SetConfigName(path, "bad name"); err == nil {
		t.Fatal("wrote a name with a space")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Error("a refused rename changed the file")
	}
}
