package tunnel

import (
	"fmt"
	"net"
	"net/http"
	"path"
	"sort"
	"strings"
)

// Route sends requests under one path prefix to one local port. A share with
// routes is a whole project behind one address: the gateway on this machine
// picks the service for each request, and the relay never learns the shape of
// the project or gets to name a port.
type Route struct {
	// Prefix is "/" or a path with no trailing slash. It matches the path
	// itself and anything under it at a segment boundary: "/api" matches
	// "/api" and "/api/notes", never "/apis".
	Prefix string
	// Port is the local port the service listens on.
	Port int
	// Strip removes Prefix before the request reaches the service, and sends
	// it in X-Forwarded-Prefix instead.
	Strip bool
	// Service names the route in logs and error pages.
	Service string
}

// route is a Route with its dial address worked out once.
type route struct {
	Route
	addr string
}

// buildRoutes checks the routes and orders them longest prefix first, so the
// first match is the most specific one.
func buildRoutes(host string, in []Route) ([]route, error) {
	out := make([]route, 0, len(in))
	seen := map[string]bool{}
	for _, r := range in {
		if r.Port < 1 || r.Port > 65535 {
			return nil, fmt.Errorf("tunnel: route %q: %d is not a port", r.Prefix, r.Port)
		}
		if !validPrefix(r.Prefix) {
			return nil, fmt.Errorf("tunnel: %q is not a route prefix", r.Prefix)
		}
		if seen[r.Prefix] {
			return nil, fmt.Errorf("tunnel: route %q is declared twice", r.Prefix)
		}
		if r.Strip && r.Prefix == "/" {
			return nil, fmt.Errorf("tunnel: route / cannot strip")
		}
		seen[r.Prefix] = true
		out = append(out, route{Route: r, addr: net.JoinHostPort(host, fmt.Sprint(r.Port))})
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].Prefix) > len(out[j].Prefix) })
	return out, nil
}

func validPrefix(p string) bool {
	if p == "/" {
		return true
	}
	return strings.HasPrefix(p, "/") && !strings.HasSuffix(p, "/") && path.Clean(p) == p
}

// entryRoute is the route liveness follows: "/" when there is one, else the
// shortest prefix.
func entryRoute(rs []route) route {
	for _, r := range rs {
		if r.Prefix == "/" {
			return r
		}
	}
	return rs[len(rs)-1]
}

func prefixMatches(prefix, p string) bool {
	if prefix == "/" {
		return strings.HasPrefix(p, "/")
	}
	if !strings.HasPrefix(p, prefix) {
		return false
	}
	rest := p[len(prefix):]
	return rest == "" || rest[0] == '/'
}

// pathProblem is why a request path is refused before routing, or "".
//
// The gateway and the service must agree on which path was asked for, or a
// request can be routed by one reading and served by another: a "/api/../admin"
// that the gateway sends to the api and the api resolves to its own /admin, or
// an encoded slash that one side splits and the other does not. So anything a
// path parser could read two ways is refused outright rather than normalised.
// Browsers never send these; scanners do.
func pathProblem(req *http.Request) string {
	if req.URL == nil {
		return "the request has no path"
	}
	if req.Method == http.MethodConnect || req.URL.Opaque != "" || req.URL.IsAbs() {
		return "only origin-form paths are routed"
	}
	p := req.URL.Path
	if p == "" || p[0] != '/' {
		return "the path must start with /"
	}
	raw := strings.ToLower(req.URL.EscapedPath())
	if strings.Contains(raw, "%2f") || strings.Contains(raw, "%5c") || strings.Contains(p, `\`) {
		return "the path contains an encoded slash or a backslash"
	}
	if strings.Contains(p, "//") {
		return "the path contains an empty segment"
	}
	clean := path.Clean(p)
	if strings.HasSuffix(p, "/") && clean != "/" {
		clean += "/"
	}
	if clean != p {
		return "the path contains . or .. segments"
	}
	return ""
}

// pick chooses the route for a request. ok is false when no route covers the
// path; problem is set when the path is refused before routing.
func (c *client) pick(req *http.Request) (r route, ok bool, problem string) {
	if !c.grouped {
		return c.routes[0], true, ""
	}
	if problem = pathProblem(req); problem != "" {
		return route{}, false, problem
	}
	for _, candidate := range c.routes {
		if prefixMatches(candidate.Prefix, req.URL.Path) {
			return candidate, true, ""
		}
	}
	return route{}, false, ""
}

// strip removes the route's prefix from the request path and records it in
// X-Forwarded-Prefix, the header frameworks read to rebuild their own URLs.
func strip(req *http.Request, prefix string) {
	trim := func(p string) string {
		p = strings.TrimPrefix(p, prefix)
		if p == "" {
			return "/"
		}
		return p
	}
	req.URL.Path = trim(req.URL.Path)
	if req.URL.RawPath != "" {
		// A prefix holds no characters that need encoding, so the raw path
		// begins with exactly the same bytes.
		req.URL.RawPath = trim(req.URL.RawPath)
	}
	req.Header.Set("X-Forwarded-Prefix", prefix)
}

// writeStatus answers on the stream itself with a short plain-text page.
func writeStatus(w interface{ Write([]byte) (int, error) }, code int, body string) {
	fmt.Fprintf(w, "HTTP/1.1 %d %s\r\n"+
		"Content-Type: text/plain; charset=utf-8\r\n"+
		"Content-Length: %d\r\n"+
		"Connection: close\r\n\r\n%s", code, http.StatusText(code), len(body), body)
}
