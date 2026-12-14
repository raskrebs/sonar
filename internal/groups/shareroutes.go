package groups

import (
	"fmt"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// FieldShareRoutes is the top-level key that maps public paths to services
// for a whole-project share.
//
// It describes the project's shape, not its reach: nothing in it makes
// anything public. A share is still created at runtime with `sonar share`,
// and `sonar up` ignores the key entirely. That is why it may sit in a
// committed file while `share:` may not (see rejectShareKey).
const FieldShareRoutes = "share_routes"

// ShareRoute is one entry of `share_routes`: requests whose path is Prefix or
// starts with Prefix + "/" go to Service.
//
// Strip removes Prefix before the request reaches the service, for a service
// that serves from its root. It is off by default, because a service that
// owns its own prefix needs nothing rewritten and keeps knowing its real
// paths.
type ShareRoute struct {
	Prefix  string
	Service string
	Strip   bool
}

// ShareRoutes is the ordered list from `share_routes`. Order is the file's;
// matching is by longest prefix, so order never changes where a request goes.
type ShareRoutes []ShareRoute

// UnmarshalYAML reads both spellings of a route:
//
//	share_routes:
//	  /: web
//	  /api: api
//	  /legacy: {service: old, strip: true}
func (r *ShareRoutes) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
		*r = nil
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: %s must map paths to services, like `/api: api`", n.Line, FieldShareRoutes)
	}
	out := make(ShareRoutes, 0, len(n.Content)/2)
	seen := map[string]int{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		route := ShareRoute{Prefix: k.Value}
		if line, dup := seen[k.Value]; dup {
			return fmt.Errorf("line %d: %s has %q twice (first on line %d)", k.Line, FieldShareRoutes, k.Value, line)
		}
		seen[k.Value] = k.Line
		switch v.Kind {
		case yaml.ScalarNode:
			route.Service = v.Value
		case yaml.MappingNode:
			var long struct {
				Service string `yaml:"service"`
				Strip   bool   `yaml:"strip"`
			}
			if err := v.Decode(&long); err != nil {
				return fmt.Errorf("line %d: %s %q: %w", v.Line, FieldShareRoutes, k.Value, err)
			}
			for j := 0; j+1 < len(v.Content); j += 2 {
				switch v.Content[j].Value {
				case "service", "strip":
				default:
					return fmt.Errorf("line %d: %s %q has %q; a route takes service and strip",
						v.Content[j].Line, FieldShareRoutes, k.Value, v.Content[j].Value)
				}
			}
			route.Service, route.Strip = long.Service, long.Strip
		default:
			return fmt.Errorf("line %d: %s %q must name a service", v.Line, FieldShareRoutes, k.Value)
		}
		out = append(out, route)
	}
	*r = out
	return nil
}

// MarshalYAML writes the routes back in their short form where possible, in
// the file's order.
func (r ShareRoutes) MarshalYAML() (any, error) {
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, route := range r {
		key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: route.Prefix}
		var val *yaml.Node
		if route.Strip {
			val = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle, Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "service"},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: route.Service},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "strip"},
				{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"},
			}}
		} else {
			val = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: route.Service}
		}
		n.Content = append(n.Content, key, val)
	}
	return n, nil
}

// Entry is the route the share's liveness follows: `/` when there is one,
// otherwise the first route in the file.
func (r ShareRoutes) Entry() (ShareRoute, bool) {
	for _, route := range r {
		if route.Prefix == "/" {
			return route, true
		}
	}
	if len(r) == 0 {
		return ShareRoute{}, false
	}
	return r[0], true
}

// Match returns the route a request path goes to: the longest prefix that is
// the whole path or ends at a segment boundary. `/api` matches `/api` and
// `/api/notes`, never `/apis`.
func (r ShareRoutes) Match(path string) (ShareRoute, bool) {
	best, found := ShareRoute{}, false
	for _, route := range r {
		if !PrefixMatches(route.Prefix, path) {
			continue
		}
		if !found || len(route.Prefix) > len(best.Prefix) {
			best, found = route, true
		}
	}
	return best, found
}

// PrefixMatches reports whether prefix covers path at a segment boundary.
func PrefixMatches(prefix, path string) bool {
	if prefix == "/" {
		return strings.HasPrefix(path, "/")
	}
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	rest := path[len(prefix):]
	return rest == "" || rest[0] == '/'
}

// routePathChars is everything a declared prefix may contain. Deliberately
// narrow: a prefix is compared with the decoded request path, so nothing in it
// may need encoding, and nothing in it may mean something to a path parser.
func routePathOK(p string) bool {
	for _, c := range p {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '/', c == '-', c == '_', c == '.', c == '~':
		default:
			return false
		}
	}
	return true
}

// shareRouteProblems validates `share_routes` against the services.
func (c *Config) shareRouteProblems() []string {
	var problems []string
	where := FieldShareRoutes
	folded := map[string]string{}
	for _, route := range c.ShareRoutes {
		p := route.Prefix
		// Routing is case-sensitive, as paths are. Two prefixes that differ
		// only in case are almost always one route written twice, and
		// which one a visitor reaches would depend on how they typed it.
		if other, ok := folded[strings.ToLower(p)]; ok && other != p {
			problems = append(problems, fmt.Sprintf("%s: %q and %q differ only in case; routing is case-sensitive, so keep one", where, other, p))
		}
		folded[strings.ToLower(p)] = p
		switch {
		case !strings.HasPrefix(p, "/"):
			problems = append(problems, fmt.Sprintf("%s: %q must start with /", where, p))
			continue
		case p != "/" && strings.HasSuffix(p, "/"):
			problems = append(problems, fmt.Sprintf("%s: %q must not end with /; write %q", where, p, strings.TrimRight(p, "/")))
			continue
		case !routePathOK(p):
			problems = append(problems, fmt.Sprintf("%s: %q may only use letters, digits, / - _ . and ~", where, p))
			continue
		}
		for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
			if p != "/" && (seg == "" || seg == "." || seg == "..") {
				problems = append(problems, fmt.Sprintf("%s: %q has an empty, . or .. segment", where, p))
				break
			}
		}
		if route.Strip && p == "/" {
			problems = append(problems, fmt.Sprintf("%s: / cannot strip; there is no prefix to remove", where))
		}
		svc, ok := c.ServiceNamed(route.Service)
		switch {
		case strings.TrimSpace(route.Service) == "":
			problems = append(problems, fmt.Sprintf("%s: %q names no service", where, p))
		case !ok:
			problems = append(problems, fmt.Sprintf("%s: %q goes to %q, which is not a service in this file", where, p, route.Service))
		case !svc.HasPort():
			problems = append(problems, fmt.Sprintf("%s: %q goes to %s, which declares no port", where, p, route.Service))
		}
	}
	return problems
}

// RefPublicURL is `${public_url}`: the address a visitor uses to reach this
// project. While this daemon holds a live share of the project it is the
// share's URL; otherwise it is the URL of the service on the entry route, so
// the same file works unshared. It is resolved when a service starts, like
// every other reference, so a service that reads it is restarted to see a new
// value.
const RefPublicURL = "public_url"

var publicURLToken = "${" + RefPublicURL + "}"

// UsesPublicURL reports whether text refers to `${public_url}`.
func UsesPublicURL(text string) bool { return strings.Contains(text, publicURLToken) }

// ServiceUsesPublicURL reports whether a service's cmd or env refers to
// `${public_url}`.
func ServiceUsesPublicURL(s Service) bool {
	if UsesPublicURL(s.Cmd) {
		return true
	}
	for _, v := range s.Env {
		if UsesPublicURL(v) {
			return true
		}
	}
	return false
}

// ExpandPublicURL replaces `${public_url}` with url. An empty url leaves the
// reference as written, like any reference that cannot be resolved.
func ExpandPublicURL(text, url string) string {
	if url == "" {
		return text
	}
	return strings.ReplaceAll(text, publicURLToken, url)
}

var (
	publicMu     sync.RWMutex
	publicSource func(group string) (string, bool)
)

// SetPublicURLSource is how the share package tells the groups package which
// projects are shared right now. Nil clears it.
func SetPublicURLSource(f func(group string) (string, bool)) {
	publicMu.Lock()
	publicSource = f
	publicMu.Unlock()
}

// LivePublicURL is the URL of a live share of group, if this daemon holds one.
func LivePublicURL(group string) (string, bool) {
	publicMu.RLock()
	f := publicSource
	publicMu.RUnlock()
	if f == nil {
		return "", false
	}
	return f(group)
}

// publicURLProblems refuses `${public_url}` in a file with no share_routes:
// with no entry route there is no address it could ever be.
func (c *Config) publicURLProblems() []string {
	if len(c.ShareRoutes) > 0 {
		return nil
	}
	var out []string
	for _, s := range c.Services {
		if ServiceUsesPublicURL(s) {
			out = append(out, fmt.Sprintf("service %s: %s needs %s, to know which service is the entry", s.Name, publicURLToken, FieldShareRoutes))
		}
	}
	return out
}

// startedWith remembers the ${public_url} each running service was started
// with, keyed by group and service, so the share can say exactly which
// services hold an address that is no longer the right one: the local one
// after a share starts, the share's after it stops. A service with no entry
// is unknown and is assumed to need a restart.
var startedWith sync.Map

func startedKey(group, service string) string { return group + "\x00" + service }

// RecordPublicURL notes the ${public_url} a service of group was started with.
func RecordPublicURL(group, service, url string) {
	startedWith.Store(startedKey(group, service), url)
}

// StartedWithPublicURL is the ${public_url} a service was last started with.
func StartedWithPublicURL(group, service string) (string, bool) {
	v, ok := startedWith.Load(startedKey(group, service))
	if !ok {
		return "", false
	}
	return v.(string), true
}
