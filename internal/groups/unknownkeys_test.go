package groups

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestUnknownKeysNamesTyposWithAGuess: a misspelt key loads as nothing, so it
// is listed with where it is and what it was probably meant to be.
func TestUnknownKeysNamesTyposWithAGuess(t *testing.T) {
	path := filepath.Join(t.TempDir(), ConfigName)
	if err := os.WriteFile(path, []byte("name: x\nservices:\n  - name: api\n    cmd: x\n    prot: 3000\n    xyzzy: 1\nport: [9229]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := UnknownKeys(path)
	want := []UnknownKey{
		{Key: "prot", Line: 5, Service: "api", Guess: "port"},
		{Key: "xyzzy", Line: 6, Service: "api"},
		{Key: "port", Line: 7, Guess: "ports"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("UnknownKeys =\n%+v\nwant\n%+v", got, want)
	}
}

// TestKnownKeysMatchTheStructs: a key added to Config or Service is a key
// UnknownKeys must not report.
func TestKnownKeysMatchTheStructs(t *testing.T) {
	for _, tc := range []struct {
		typ   reflect.Type
		known []string
	}{{reflect.TypeOf(Config{}), knownConfigKeys}, {reflect.TypeOf(Service{}), knownServiceKeys}} {
		for i := 0; i < tc.typ.NumField(); i++ {
			name, _, _ := strings.Cut(tc.typ.Field(i).Tag.Get("yaml"), ",")
			if name == "" || name == "-" {
				continue
			}
			if !slices.Contains(tc.known, name) {
				t.Errorf("%s.%s is read as %q, which UnknownKeys does not know", tc.typ.Name(), tc.typ.Field(i).Name, name)
			}
		}
	}
}
