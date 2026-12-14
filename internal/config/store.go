package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/raskrebs/sonar/internal/filelock"
)

// This file is the read/modify/write half of the config used by the daemon's
// `config.get`, `config.set` and `config.path` methods. It works on a plain
// map rather than the Config struct so a key this build does not know about
// survives a round trip — a newer app writing `remote.hosts` must not have it
// deleted by an older daemon.
//
// Comments do not survive: the file is re-marshalled from the map. The
// pre-write copy at <path>.bak is what makes that recoverable.

// BackupSuffix is appended to the config path for the copy kept of the file
// each write replaces.
const BackupSuffix = ".bak"

// lockTimeout bounds how long a writer waits for another to finish. A write
// holds the lock for milliseconds, so running out means the holder is stopped
// or stuck, and failing beats hanging the daemon's config.set forever.
var lockTimeout = 10 * time.Second

func lockPath() string { return Path() + ".lock" }

// lock takes the config write lock and returns the function that releases it.
// Every write to the config file happens under it.
//
// Several processes write the file — the daemon's `config.set`, `sonar remote
// add`, `sonar config set|unset`, `sonar doctor --fix` — and the rename only
// keeps the file from being half-written. Without the lock, two writers that
// start together both read the same old file and the second rename silently
// drops the first one's change.
//
// The lock is not re-entrant: a second handle in the same process is a
// separate holder, so code that holds it must not take it again.
//
// The lock file is never removed. Removing it would let a writer that opened
// the old file lock an orphaned inode while the next writer locks a fresh one,
// and both would go ahead. On a filesystem that cannot lock at all (an NFS home
// without a lock daemon) the write goes ahead unlocked, as it did before the
// lock existed.
func lock() (func(), error) {
	path := lockPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
	}
	f, err := openLockFile(path)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}
	switch err := filelock.Lock(f, lockTimeout); {
	case err == nil:
		return func() {
			_ = filelock.Unlock(f)
			_ = f.Close()
		}, nil
	case errors.Is(err, filelock.ErrUnsupported):
		_ = f.Close()
		return func() {}, nil
	case errors.Is(err, filelock.ErrLocked):
		_ = f.Close()
		return nil, fmt.Errorf("another sonar process has been writing %s for over %s; "+
			"if none is running, delete %s", Path(), lockTimeout, path)
	default:
		_ = f.Close()
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
}

// openLockFile opens the lock file, creating it if needed. A lock file owned
// by another user (left by `sudo sonar config set`) is opened read-only — the
// lock works on either — rather than making every later write fail.
func openLockFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if errors.Is(err, fs.ErrPermission) {
		f, err = os.Open(path)
	}
	return f, err
}

// Map reads the config file into a JSON-safe map. A missing file is an empty
// map, not an error: there is nothing wrong with never having written one.
func Map() (map[string]any, error) {
	data, err := os.ReadFile(Path())
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, fmt.Errorf("reading %s: %w", Path(), err)
	}
	var raw any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", Path(), err)
	}
	m, ok := normalize(raw).(map[string]any)
	if !ok || m == nil {
		return map[string]any{}, nil
	}
	return m, nil
}

// Apply merges patch into the config file and writes it back. A null value in
// the patch removes the key; a nested map is merged key by key rather than
// replacing the whole subtree, so setting `list.sort` leaves `list.columns`
// alone. The written config is returned.
//
// The merged config has to parse and validate as a Config; if it does not,
// nothing is written and the validation messages come back as the error.
//
// The read, merge and write all happen under the config write lock, so no
// concurrent Apply, in any process, is lost.
func Apply(patch map[string]any) (map[string]any, error) {
	unlock, err := lock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	current, err := Map()
	if err != nil {
		return nil, err
	}
	merged := merge(current, patch)
	body, err := encodeValid(merged)
	if err != nil {
		return nil, err
	}
	if err := writeLocked(body); err != nil {
		return nil, err
	}
	return merged, nil
}

// writeLocked replaces the config file with body: it copies the current file
// to <path>.bak, then writes a temporary file beside it and renames it over
// the config, so a crash mid-write cannot leave a half-written config. The
// caller holds the write lock, which also created the directory.
func writeLocked(body []byte) error {
	path := Path()
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
		if err := backup(path, mode); err != nil {
			return err
		}
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	return nil
}

// BackupPath is where each write parks the previous config.
func BackupPath() string { return Path() + BackupSuffix }

func backup(path string, mode os.FileMode) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if err := os.WriteFile(path+BackupSuffix, data, mode); err != nil {
		return fmt.Errorf("writing %s: %w", path+BackupSuffix, err)
	}
	return nil
}

// merge deep-merges patch into base and returns a new map. A nil value deletes
// the key; two maps merge; anything else replaces.
func merge(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range patch {
		if v == nil {
			delete(out, k)
			continue
		}
		sub, isMap := normalize(v).(map[string]any)
		cur, wasMap := out[k].(map[string]any)
		if isMap && wasMap {
			out[k] = merge(cur, sub)
			continue
		}
		out[k] = normalize(v)
	}
	return out
}

// encodeValid encodes a merged config as YAML, after checking that it still
// decodes into Config and that every setting is one this build accepts.
func encodeValid(m map[string]any) ([]byte, error) {
	body, err := yaml.Marshal(denormalize(m))
	if err != nil {
		return nil, fmt.Errorf("encoding the config: %w", err)
	}
	cfg := &Config{}
	if err := yaml.Unmarshal(body, cfg); err != nil {
		return nil, fmt.Errorf("the merged config is not valid: %w", err)
	}
	if warnings := validate(cfg); len(warnings) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(warnings, "; "))
	}
	return body, nil
}

// normalize turns what YAML decoding produces into JSON-safe values: map keys
// become strings and nested containers are converted in place.
func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = normalize(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = normalize(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = normalize(t[i])
		}
		return out
	default:
		return v
	}
}

// denormalize is the inverse of normalize for the one case that matters:
// `services` is keyed by port number, and writing "9000" as a quoted string
// would stop Load from parsing it back.
func denormalize(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		if list, isList := v.([]any); isList {
			out := make([]any, len(list))
			for i := range list {
				out[i] = denormalize(list[i])
			}
			return out
		}
		return v
	}
	numeric := len(m) > 0
	for k := range m {
		if _, err := strconv.Atoi(k); err != nil {
			numeric = false
			break
		}
	}
	if !numeric {
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = denormalize(val)
		}
		return out
	}
	out := make(map[int]any, len(m))
	for k, val := range m {
		n, _ := strconv.Atoi(k)
		out[n] = denormalize(val)
	}
	return out
}
