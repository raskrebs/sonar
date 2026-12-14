package share

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/raskrebs/sonar/internal/daemon/rpc"
	"github.com/raskrebs/sonar/internal/state"
)

const notesYAML = `name: notes
share_routes:
  /: web
  /api: api
services:
  - name: db
    port: 5432
  - name: api
    port: auto
    env:
      PUBLIC_URL: ${public_url}
  - name: web
    port: 3000
`

// projectSnapshot is the notes project with its config on disk and the given
// services running on the given ports.
func projectSnapshot(t *testing.T, yaml string, running map[string]int) state.Snapshot {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "sonar.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	g := state.Group{
		Host: state.LocalhostName, Name: "notes", Repo: "notes",
		RootDir: &dir, ConfigPath: &path,
	}
	for _, name := range []string{"db", "api", "web"} {
		svc := state.Service{Name: name}
		if port, ok := running[name]; ok {
			svc.Running = true
			svc.PortActual = ptr(port)
		}
		g.Services = append(g.Services, svc)
	}
	snap := snapWith()
	snap.Groups = []state.Group{g}
	return snap
}

func groupParams(check bool) rpc.ShareCreateParams {
	return rpc.ShareCreateParams{Group: ptr("notes"), Reach: ReachPublic, Check: check}
}

func failed(checks []rpc.ShareCheck) []string {
	var out []string
	for _, c := range checks {
		if !c.OK {
			out = append(out, c.Text)
		}
	}
	return out
}

func TestACheckPublishesNothing(t *testing.T) {
	e := newEnv(t)
	snap := projectSnapshot(t, notesYAML, map[string]int{"db": 5432, "api": 8123, "web": 3000})

	share, _, checks, err := e.m.CreateGroup(context.Background(), snap, rpc.ShareCreateParams{Group: ptr("notes"), Check: true})
	if err != nil {
		t.Fatal(err)
	}
	if share.ID != "" || len(e.dialer.configs()) != 0 {
		t.Fatalf("a check published %+v", share)
	}
	if f := failed(checks); len(f) != 0 {
		t.Fatalf("failed checks: %v", f)
	}
	joined := checksText(checks)
	for _, want := range []string{"2 share routes", "/api", "api :8123", "db has no route and stays private", "api reads ${public_url}"} {
		if !strings.Contains(joined, want) {
			t.Errorf("checks lack %q:\n%s", want, joined)
		}
	}
}

func checksText(checks []rpc.ShareCheck) string {
	var b strings.Builder
	for _, c := range checks {
		b.WriteString(c.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestARouteToAStoppedServiceFailsAndPublishesNothing(t *testing.T) {
	e := newEnv(t)
	snap := projectSnapshot(t, notesYAML, map[string]int{"web": 3000})

	share, _, checks, err := e.m.CreateGroup(context.Background(), snap, groupParams(false))
	if err != nil {
		t.Fatal(err)
	}
	if share.ID != "" || len(e.dialer.configs()) != 0 {
		t.Fatalf("published with a failed check: %+v", share)
	}
	f := failed(checks)
	if len(f) != 1 || !strings.Contains(f[0], "api is not running") {
		t.Fatalf("failed = %v", f)
	}
}

func TestNoShareRoutesIsAFailedCheckWithAnExample(t *testing.T) {
	e := newEnv(t)
	yaml := "name: notes\nservices:\n  - name: web\n    port: 3000\n"
	snap := projectSnapshot(t, yaml, map[string]int{"web": 3000})

	_, _, checks, err := e.m.CreateGroup(context.Background(), snap, groupParams(false))
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 1 || checks[0].OK || !strings.Contains(checks[0].Hint, "/: web") {
		t.Fatalf("checks = %+v", checks)
	}
}

func TestAnUnknownProjectIsNotFound(t *testing.T) {
	e := newEnv(t)
	snap := projectSnapshot(t, notesYAML, nil)
	p := groupParams(false)
	p.Group = ptr("nope")
	_, _, _, err := e.m.CreateGroup(context.Background(), snap, p)
	if codeOf(t, err) != rpc.CodeNotFound {
		t.Fatalf("err = %v", err)
	}
}

func TestAProjectShareRoutesThroughOneTunnel(t *testing.T) {
	e := newEnv(t)
	snap := projectSnapshot(t, notesYAML, map[string]int{"db": 5432, "api": 8123, "web": 3000})
	ctx := context.Background()

	share, notes, _, err := e.m.CreateGroup(ctx, snap, groupParams(false))
	if err != nil {
		t.Fatal(err)
	}
	if share.URL == "" || share.TargetGroup == nil || *share.TargetGroup != "notes" || share.TargetService != nil {
		t.Fatalf("share = %+v", share)
	}
	if len(share.Routes) != 2 || share.TargetPort != 3000 {
		t.Fatalf("routes = %+v, entry port %d", share.Routes, share.TargetPort)
	}
	if _, ok := e.relay.byKey["committed:notes\x00notes\x00"+GroupService]; !ok {
		t.Fatalf("the relay holds %v, want the project key", keys(e.relay.byKey))
	}

	cfgs := e.dialer.configs()
	if len(cfgs) != 1 || len(cfgs[0].Routes) != 2 || cfgs[0].LocalPort != 0 {
		t.Fatalf("tunnel configs = %+v", cfgs)
	}
	for _, r := range cfgs[0].Routes {
		if r.Service == "db" || r.Port == 5432 {
			t.Fatalf("the database is routed: %+v", r)
		}
	}
	if len(notes) != 2 || !strings.Contains(notes[0], "api") || notes[1] != "sonar down --only api && sonar up --only api" {
		t.Fatalf("notes = %v", notes)
	}

	if url, ok := e.m.PublicURL("notes"); !ok || url != share.URL {
		t.Fatalf("PublicURL = %q, %v", url, ok)
	}

	again, _, _, err := e.m.CreateGroup(ctx, snap, groupParams(false))
	if err != nil || again.ID != share.ID {
		t.Fatalf("second share = %+v, %v; want the same share", again, err)
	}

	stopped, err := e.m.Stop(ctx, rpc.ShareStopParams{ID: ptr("notes")})
	if err != nil || len(stopped) != 1 || stopped[0] != share.ID {
		t.Fatalf("stop by project name = %v, %v", stopped, err)
	}
	if _, ok := e.m.PublicURL("notes"); ok {
		t.Fatal("PublicURL survives the stop")
	}
}

func TestAProjectShareAndAServiceShareKeepTwoURLs(t *testing.T) {
	e := newEnv(t)
	e.relay.limit = 2
	snap := projectSnapshot(t, notesYAML, map[string]int{"api": 8123, "web": 3000})
	ctx := context.Background()

	project, _, _, err := e.m.CreateGroup(ctx, snap, groupParams(false))
	if err != nil {
		t.Fatal(err)
	}
	// The same checkout's web service, shared on its own.
	snap.Ports = append(snap.Ports, state.Port{Host: state.LocalhostName, Port: 3000, PID: 1,
		Group: ptr("notes"), ProjectRoot: snap.Groups[0].RootDir})
	single, _, err := e.m.Create(ctx, snap, createParams(3000, ReachPublic))
	if err != nil {
		t.Fatal(err)
	}
	if single.URL == project.URL {
		t.Fatalf("both shares got %s", single.URL)
	}
}

func TestAWorktreeIsNamedByItsConfig(t *testing.T) {
	e := newEnv(t)
	snap := projectSnapshot(t, notesYAML, map[string]int{"api": 8123, "web": 3000})
	// The worktree is the group with the config; the main checkout has none.
	wt := snap.Groups[0]
	wt.Name, wt.Worktree = "notes@feat", "feat"
	main := state.Group{Host: state.LocalhostName, Name: "notes", Repo: "notes", RootDir: ptr("/src/notes")}
	snap.Groups = []state.Group{main, wt}

	_, _, _, err := e.m.CreateGroup(context.Background(), snap, groupParams(true))
	if codeOf(t, err) != rpc.CodeInvalidParams {
		t.Fatalf("err = %v", err)
	}
	var re *rpc.Error
	errors.As(err, &re)
	if !strings.Contains(re.Data.Hint, "`sonar share notes@feat`") {
		t.Fatalf("hint = %q, want it to name the worktree", re.Data.Hint)
	}

	_, _, checks, err := e.m.CreateGroup(context.Background(), snap,
		rpc.ShareCreateParams{ConfigPath: wt.ConfigPath, Check: true})
	if err != nil || len(failed(checks)) != 0 {
		t.Fatalf("by config path: %v, failed %v", err, failed(checks))
	}
}

func TestTheLimitNamesAProjectShareByItsProject(t *testing.T) {
	var body limitBody
	body.Live.ServiceName = GroupService
	body.Live.Repo, body.Live.Worktree = "notes", "notes@feat"
	body.Live.URL = "https://x.share.test"
	got := limitDetail(body)
	if got != "already sharing the project notes@feat at https://x.share.test" {
		t.Fatalf("detail = %q", got)
	}
}

func TestSharingAgainAppliesChangedRoutesOnTheSameURL(t *testing.T) {
	e := newEnv(t)
	snap := projectSnapshot(t, notesYAML, map[string]int{"api": 8123, "web": 3000})
	ctx := context.Background()

	first, _, _, err := e.m.CreateGroup(ctx, snap, groupParams(false))
	if err != nil {
		t.Fatal(err)
	}
	// share_routes edited while shared: /api is dropped.
	path := *snap.Groups[0].ConfigPath
	if err := os.WriteFile(path, []byte(strings.Replace(notesYAML, "  /api: api\n", "", 1)), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _, checks, err := e.m.CreateGroup(ctx, snap, rpc.ShareCreateParams{Group: ptr("notes"), Check: true})
	if err != nil {
		t.Fatal(err)
	}
	if f := failed(checks); len(f) != 1 || !strings.Contains(f[0], "routes it started with") {
		t.Fatalf("check on a stale share: failed = %v", f)
	}

	again, _, _, err := e.m.CreateGroup(ctx, snap, groupParams(false))
	if err != nil {
		t.Fatal(err)
	}
	if again.URL != first.URL || len(again.Routes) != 1 {
		t.Fatalf("re-share = %s %+v, want %s with one route", again.URL, again.Routes, first.URL)
	}
	cfgs := e.dialer.configs()
	if len(cfgs) != 2 || len(cfgs[1].Routes) != 1 {
		t.Fatalf("tunnels = %+v", cfgs)
	}
	if n := len(e.m.List()); n != 1 {
		t.Fatalf("%d shares listed after the re-share, want 1", n)
	}
}
