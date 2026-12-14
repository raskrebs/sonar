package tunnel

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// namedApp answers every request with its own name, the path it saw and the
// prefix header, and counts what it served.
func namedApp(t *testing.T, name string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprintf(w, "%s %s prefix=%s", name, r.URL.EscapedPath(), r.Header.Get("X-Forwarded-Prefix"))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func runRouted(t *testing.T, routes []Route) *relaySession {
	t.Helper()
	fr := newFakeRelay(t)
	run := runClient(t, fr, Config{Routes: routes})
	run.waitState(t, StateConnected)
	return fr.wait(t)
}

func TestRoutesEachPathToItsService(t *testing.T) {
	web, _ := namedApp(t, "web")
	api, _ := namedApp(t, "api")
	old, _ := namedApp(t, "old")
	rs := runRouted(t, []Route{
		{Prefix: "/", Port: appPort(t, web), Service: "web"},
		{Prefix: "/api", Port: appPort(t, api), Service: "api"},
		{Prefix: "/api/v1/legacy", Port: appPort(t, old), Service: "old", Strip: true},
	})

	cases := []struct{ path, want string }{
		{"/", "web / prefix="},
		{"/notes/3", "web /notes/3 prefix="},
		{"/api", "api /api prefix="},
		{"/api/notes", "api /api/notes prefix="},
		{"/apis", "web /apis prefix="}, // a segment boundary, not a string prefix
		{"/api/v1/legacy/x", "old /x prefix=/api/v1/legacy"},
		{"/api/v1/legacy", "old / prefix=/api/v1/legacy"},
		{"/api/v1/legacyx", "api /api/v1/legacyx prefix="},
		{"/api/hello%20there", "api /api/hello%20there prefix="},
	}
	for _, c := range cases {
		resp, body := rs.get(t, c.path)
		if resp.StatusCode != http.StatusOK || body != c.want {
			t.Errorf("GET %s: %d %q, want 200 %q", c.path, resp.StatusCode, body, c.want)
		}
	}
}

func TestAPathNoRouteCoversIsA404(t *testing.T) {
	api, hits := namedApp(t, "api")
	rs := runRouted(t, []Route{{Prefix: "/api", Port: appPort(t, api), Service: "api"}})

	resp, body := rs.get(t, "/admin")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status %d, want 404 (%q)", resp.StatusCode, body)
	}
	if hits.Load() != 0 {
		t.Errorf("the api served %d requests for a path it has no route for", hits.Load())
	}
}

// A path the gateway and the service could read two ways is refused, so a
// request can never be routed by one reading and served by the other.
func TestRefusesPathsThatCouldBeReadTwoWays(t *testing.T) {
	web, webHits := namedApp(t, "web")
	api, apiHits := namedApp(t, "api")
	rs := runRouted(t, []Route{
		{Prefix: "/", Port: appPort(t, web), Service: "web"},
		{Prefix: "/api", Port: appPort(t, api), Service: "api"},
	})

	for _, p := range []string{
		"/api/../admin",
		"/api/./notes",
		"/api%2f..%2fadmin",
		"/api%2Fnotes",
		"/api%5cnotes",
		"/api//notes",
		"/api/%2e%2e/admin",
	} {
		resp, body := rs.get(t, p)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s: %d %q, want 400", p, resp.StatusCode, body)
		}
	}
	if n := webHits.Load() + apiHits.Load(); n != 0 {
		t.Errorf("%d refused requests reached a service", n)
	}
}

// keepAliveApp ignores Connection: close and serves every request it can read
// off a connection, the way some real servers do. It counts each request path.
func keepAliveApp(t *testing.T) (int, func() []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var seen []string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				for {
					req, err := http.ReadRequest(br)
					if err != nil {
						return
					}
					_, _ = io.Copy(io.Discard, req.Body)
					mu.Lock()
					seen = append(seen, req.URL.Path)
					mu.Unlock()
					body := "served " + req.URL.Path
					fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
				}
			}(conn)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

// One stream carries one exchange. Bytes after the request are a second
// request that never went through routing, so they must reach nobody, even a
// service that would happily read them.
func TestASecondRequestOnTheSameStreamReachesNobody(t *testing.T) {
	webPort, served := keepAliveApp(t)
	api, apiHits := namedApp(t, "api")
	rs := runRouted(t, []Route{
		{Prefix: "/", Port: webPort, Service: "web"},
		{Prefix: "/api", Port: appPort(t, api), Service: "api"},
	})

	stream, err := rs.sess.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	smuggled := "GET /page HTTP/1.1\r\nHost: share.test\r\n\r\n" +
		"GET /api/../admin-only HTTP/1.1\r\nHost: share.test\r\n\r\n"
	if _, err := io.WriteString(stream, smuggled); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(stream), nil)
	if err != nil {
		t.Fatalf("reading the response: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "served /page" {
		t.Errorf("first response %q", body)
	}
	time.Sleep(200 * time.Millisecond)
	if got := served(); len(got) != 1 || apiHits.Load() != 0 {
		t.Errorf("web served %v and api %d; only the first request should have been served",
			got, apiHits.Load())
	}
}

// A share of one port keeps behaving exactly as before: every path, however
// odd, goes to the one service, which is the only thing that could read it.
func TestAPlainShareDoesNotCheckPaths(t *testing.T) {
	web, _ := namedApp(t, "web")
	fr := newFakeRelay(t)
	run := runClient(t, fr, Config{LocalPort: appPort(t, web)})
	run.waitState(t, StateConnected)
	rs := fr.wait(t)

	resp, body := rs.get(t, "/a/../b")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(body, "web /a/../b") {
		t.Errorf("GET /a/../b: %d %q", resp.StatusCode, body)
	}
}

func TestBuildRoutesRefusesBadRoutes(t *testing.T) {
	for _, rs := range [][]Route{
		{{Prefix: "api", Port: 1}},
		{{Prefix: "/api/", Port: 1}},
		{{Prefix: "/a/../b", Port: 1}},
		{{Prefix: "/", Port: 0}},
		{{Prefix: "/", Port: 1, Strip: true}},
		{{Prefix: "/x", Port: 1}, {Prefix: "/x", Port: 2}},
	} {
		if _, err := buildRoutes("localhost", rs); err == nil {
			t.Errorf("buildRoutes(%+v) accepted", rs)
		}
	}
}

func TestLivenessFollowsTheEntryRoute(t *testing.T) {
	rs, err := buildRoutes("localhost", []Route{{Prefix: "/api", Port: 2}, {Prefix: "/", Port: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if got := entryRoute(rs).Port; got != 1 {
		t.Errorf("entry port %d, want the / route's", got)
	}
	rs, _ = buildRoutes("localhost", []Route{{Prefix: "/api/v1", Port: 3}, {Prefix: "/api", Port: 2}})
	if got := entryRoute(rs).Port; got != 2 {
		t.Errorf("entry port %d, want the shortest prefix's", got)
	}
}

// One stopped service is named in its route's 502: the rest of the project is
// still up, and "the app is not running" would say otherwise.
func TestAStoppedRouteNamesItsService(t *testing.T) {
	web, _ := namedApp(t, "web")
	api, _ := namedApp(t, "api")
	apiPort := appPort(t, api)
	rs := runRouted(t, []Route{
		{Prefix: "/", Port: appPort(t, web), Service: "web"},
		{Prefix: "/api", Port: apiPort, Service: "api"},
	})
	api.Close()

	resp, body := rs.get(t, "/api/x")
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "The api service") {
		t.Fatalf("GET /api/x: %d %q", resp.StatusCode, body)
	}
	if resp, body := rs.get(t, "/"); resp.StatusCode != http.StatusOK || body != "web / prefix=" {
		t.Fatalf("GET /: %d %q", resp.StatusCode, body)
	}
}
