package groups

import (
	"fmt"
	"os"
	"slices"

	"gopkg.in/yaml.v3"
)

// knownConfigKeys and knownServiceKeys are every key a sonar.yaml may hold.
var (
	knownConfigKeys  = []string{"name", "services", "ports", "worktree_ports"}
	knownServiceKeys = []string{"name", "cmd", "cwd", "port", "health", "description", "icon", "color", "depends_on", "env"}
)

// UnknownKeys lists the keys in the config at path that sonar does not read.
// Loading ignores them, so a file stays readable by an older sonar; that is
// also why `prot: 3000` loads without a word and leaves the service with no
// port. `sonar doctor` reports them, with the key that was probably meant.
func UnknownKeys(path string) []UnknownKey {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil
	}
	var out []UnknownKey
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if !slices.Contains(knownConfigKeys, key.Value) {
			out = append(out, unknownKey(key, "", knownConfigKeys))
			continue
		}
		if key.Value != "services" || value.Kind != yaml.SequenceNode {
			continue
		}
		for _, svc := range value.Content {
			if svc.Kind != yaml.MappingNode {
				continue
			}
			name := ""
			for j := 0; j+1 < len(svc.Content); j += 2 {
				if svc.Content[j].Value == "name" {
					name = svc.Content[j+1].Value
				}
			}
			for j := 0; j+1 < len(svc.Content); j += 2 {
				if k := svc.Content[j]; !slices.Contains(knownServiceKeys, k.Value) {
					out = append(out, unknownKey(k, name, knownServiceKeys))
				}
			}
		}
	}
	return out
}

// UnknownKey is one key sonar does not read, where it is, and the key it is
// closest to.
type UnknownKey struct {
	Key     string
	Line    int
	Service string // empty for a top-level key
	Guess   string // empty when no known key is close
}

func (u UnknownKey) String() string {
	msg := fmt.Sprintf("%q on line %d", u.Key, u.Line)
	if u.Service != "" {
		msg += " (service " + u.Service + ")"
	}
	msg += " is not a key sonar reads"
	if u.Guess != "" {
		msg += fmt.Sprintf("; did you mean %q?", u.Guess)
	}
	return msg
}

func unknownKey(key *yaml.Node, service string, known []string) UnknownKey {
	return UnknownKey{Key: key.Value, Line: key.Line, Service: service, Guess: closest(key.Value, known)}
}

// closest is the known key within two edits of s, if there is one.
func closest(s string, known []string) string {
	best, bestDist := "", 3
	for _, k := range known {
		if d := editDistance(s, k); d < bestDist {
			best, bestDist = k, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
