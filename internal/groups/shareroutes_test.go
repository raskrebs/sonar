package groups

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const routedFile = `name: notes
share_routes:
  /: web
  /api: api
  /legacy: {service: old, strip: true}
services:
  - name: db
    port: 5432
  - name: api
    port: auto
    env:
      DATABASE_URL: postgres://localhost:${db.port}/notes
      PUBLIC_URL: ${public_url}
  - name: web
    port: 3000
  - name: old
    port: 9000
`

func TestReadsShareRoutesInOrder(t *testing.T) {
	cfg, err := Parse("/p/sonar.yaml", []byte(routedFile))
	if err != nil {
		t.Fatal(err)
	}
	want := ShareRoutes{
		{Prefix: "/", Service: "web"},
		{Prefix: "/api", Service: "api"},
		{Prefix: "/legacy", Service: "old", Strip: true},
	}
	if len(cfg.ShareRoutes) != len(want) {
		t.Fatalf("routes %+v", cfg.ShareRoutes)
	}
	for i := range want {
		if cfg.ShareRoutes[i] != want[i] {
			t.Errorf("route %d is %+v, want %+v", i, cfg.ShareRoutes[i], want[i])
		}
	}
	if len(UnknownKeys(writeConfig(t, t.TempDir(), routedFile))) != 0 {
		t.Errorf("share_routes is reported as an unknown key")
	}
}

func TestShareRoutesRoundTrip(t *testing.T) {
	cfg, err := Parse("/p/sonar.yaml", []byte(routedFile))
	if err != nil {
		t.Fatal(err)
	}
	out, err := yaml.Marshal(cfg.ShareRoutes)
	if err != nil {
		t.Fatal(err)
	}
	var back ShareRoutes
	if err := yaml.Unmarshal(out, &back); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(back) != 3 || back[2] != cfg.ShareRoutes[2] || back[0] != cfg.ShareRoutes[0] {
		t.Errorf("round trip gave %+v from\n%s", back, out)
	}
}

func TestRefusesBadShareRoutes(t *testing.T) {
	cases := map[string]string{
		"no slash":        "share_routes:\n  api: api\n",
		"trailing slash":  "share_routes:\n  /api/: api\n",
		"dot dot":         "share_routes:\n  /a/../b: api\n",
		"encoded":         "share_routes:\n  /a%2fb: api\n",
		"space":           "share_routes:\n  /a b: api\n",
		"unknown service": "share_routes:\n  /: nope\n",
		"no port":         "share_routes:\n  /: worker\n",
		"strip root":      "share_routes:\n  /: {service: api, strip: true}\n",
		"unknown field":   "share_routes:\n  /x: {service: api, rewrite: true}\n",
		"duplicate":       "share_routes:\n  /x: api\n  /x: api\n",
		"not a map":       "share_routes:\n  - /: api\n",
	}
	base := "name: p\nservices:\n  - name: api\n    port: 1234\n  - name: worker\n    cmd: run\n"
	for name, routes := range cases {
		if _, err := Parse("/p/sonar.yaml", []byte(base+routes)); err == nil {
			t.Errorf("%s: accepted\n%s", name, routes)
		}
	}
}

func TestPublicURLNeedsShareRoutes(t *testing.T) {
	file := "name: p\nservices:\n  - name: api\n    port: 1\n    env:\n      U: ${public_url}\n"
	_, err := Parse("/p/sonar.yaml", []byte(file))
	if err == nil || !strings.Contains(err.Error(), "share_routes") {
		t.Errorf("err = %v, want one naming share_routes", err)
	}
}

func TestStillRefusesAShareKey(t *testing.T) {
	_, err := Parse("/p/sonar.yaml", []byte("name: p\nshare:\n  public: true\n"))
	if err == nil {
		t.Error("a share: key was accepted")
	}
}

func TestMatchUsesSegmentBoundaries(t *testing.T) {
	rs := ShareRoutes{{Prefix: "/", Service: "web"}, {Prefix: "/api", Service: "api"}, {Prefix: "/api/v2", Service: "v2"}}
	for path, want := range map[string]string{
		"/": "web", "/apis": "web", "/api": "api", "/api/x": "api", "/api/v2": "v2", "/api/v2x": "api",
	} {
		got, ok := rs.Match(path)
		if !ok || got.Service != want {
			t.Errorf("Match(%q) = %q, want %q", path, got.Service, want)
		}
	}
}

func TestExpandPublicURL(t *testing.T) {
	if got := ExpandPublicURL("${public_url}/api/cb", "https://x.share.test"); got != "https://x.share.test/api/cb" {
		t.Errorf("got %q", got)
	}
	if got := ExpandPublicURL("${public_url}", ""); got != "${public_url}" {
		t.Errorf("an unknown address should leave the reference as written, got %q", got)
	}
	// Expand leaves it alone, so an older reader passes it through untouched.
	if got := Expand("${public_url}", "api", map[string]int{"api": 1}); got != "${public_url}" {
		t.Errorf("Expand changed it to %q", got)
	}
}

// The daemon edits sonar.yaml from its own syntax tree (a rename from the
// desktop app, `sonar groups rename`); share_routes must come through intact.
func TestAnEditKeepsShareRoutes(t *testing.T) {
	path := writeConfig(t, t.TempDir(), routedFile)
	cfg, err := SetConfigName(path, "notes2")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "notes2" || len(cfg.ShareRoutes) != 3 || !cfg.ShareRoutes[2].Strip {
		t.Errorf("after the edit: name %q, routes %+v", cfg.Name, cfg.ShareRoutes)
	}
}

func TestRefusesPrefixesThatDifferOnlyInCase(t *testing.T) {
	_, err := Parse("/p/sonar.yaml", []byte("name: x\nshare_routes:\n  /api: web\n  /API: web\nservices:\n  - name: web\n    port: 3000\n"))
	if err == nil || !strings.Contains(err.Error(), "differ only in case") {
		t.Fatalf("err = %v", err)
	}
}

func TestALowercaseUnknownReferenceIsAnError(t *testing.T) {
	file := func(env string) []byte {
		return []byte("name: x\nshare_routes:\n  /: web\nservices:\n  - name: web\n    port: 3000\n    env:\n      A: " + env + "\n")
	}
	if _, err := Parse("/p/sonar.yaml", file("${public_urll}")); err == nil || !strings.Contains(err.Error(), "not a reference sonar knows") {
		t.Fatalf("a misspelt reference: err = %v", err)
	}
	for _, ok := range []string{"${public_url}", "${HOME}/x", "${NODE_ENV}", "${web.url}"} {
		if _, err := Parse("/p/sonar.yaml", file(ok)); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
}
