package config

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/raskrebs/sonar/internal/filelock"
)

// Every Apply writes a different key under the same parent map. Without the
// write lock, two writers that read the same old file each write back only
// their own key, and the later rename drops the earlier one's.
const lockTestParent = "lockcheck"

func lockTestKey(writer, i int) string { return fmt.Sprintf("w%02d_k%03d", writer, i) }

// assertAllKeys reads the config back and fails for every key that is missing
// or holds the wrong value.
func assertAllKeys(t *testing.T, writers, perWriter int) {
	t.Helper()
	m, err := Map()
	if err != nil {
		t.Fatalf("Map: %v", err)
	}
	got, _ := m[lockTestParent].(map[string]any)
	missing := 0
	for w := 0; w < writers; w++ {
		for i := 0; i < perWriter; i++ {
			k := lockTestKey(w, i)
			if v, ok := got[k]; !ok || fmt.Sprint(v) != strconv.Itoa(i) {
				missing++
				if missing <= 5 {
					t.Errorf("%s.%s = %v (present %v), want %d", lockTestParent, k, v, ok, i)
				}
			}
		}
	}
	if missing > 0 {
		t.Fatalf("%d of %d keys lost to concurrent writers", missing, writers*perWriter)
	}
	if len(got) != writers*perWriter {
		t.Errorf("%s has %d keys, want %d", lockTestParent, len(got), writers*perWriter)
	}
}

func TestApplyConcurrentWritersLoseNothing(t *testing.T) {
	tempHome(t)
	// One setting the test does not touch must also come through intact.
	if _, err := Apply(map[string]any{"list": map[string]any{"sort": "port"}}); err != nil {
		t.Fatal(err)
	}

	const writers = 64
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, writers)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			_, err := Apply(map[string]any{lockTestParent: map[string]any{lockTestKey(w, 0): 0}})
			errs <- err
		}(w)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("Apply: %v", err)
		}
	}

	assertAllKeys(t, writers, 1)
	m, _ := Map()
	if list, _ := m["list"].(map[string]any); list["sort"] != "port" {
		t.Errorf("list.sort = %v, want port: an unrelated setting was lost", m["list"])
	}
	if _, err := os.Stat(BackupPath()); err != nil {
		t.Errorf("no backup after concurrent writes: %v", err)
	}
}

// The writers in the daemon, `sonar remote add` and `sonar config set` are
// separate processes, so the lock has to hold across processes too, not just
// goroutines. This re-runs the test binary as several children that all write
// to one config.
func TestApplyConcurrentProcessesLoseNothing(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns child processes")
	}
	tempHome(t)
	home := os.Getenv("HOME")

	const procs, perProc = 6, 15
	cmds := make([]*exec.Cmd, procs)
	outs := make([][]byte, procs)
	for p := 0; p < procs; p++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestApplyLockHelperProcess$", "-test.count=1")
		cmd.Env = append(os.Environ(),
			lockHelperHomeEnv+"="+home,
			lockHelperWriterEnv+"="+strconv.Itoa(p),
			lockHelperCountEnv+"="+strconv.Itoa(perProc),
		)
		cmds[p] = cmd
	}
	var wg sync.WaitGroup
	errs := make([]error, procs)
	for p, cmd := range cmds {
		wg.Add(1)
		go func(p int, cmd *exec.Cmd) {
			defer wg.Done()
			outs[p], errs[p] = cmd.CombinedOutput()
		}(p, cmd)
	}
	wg.Wait()
	for p := range cmds {
		if errs[p] != nil {
			t.Fatalf("writer process %d: %v\n%s", p, errs[p], outs[p])
		}
	}

	assertAllKeys(t, procs, perProc)
	if _, err := os.Stat(lockPath()); err != nil {
		t.Errorf("lock file: %v", err)
	}
}

const (
	lockHelperHomeEnv   = "SONAR_TEST_LOCK_HELPER_HOME"
	lockHelperWriterEnv = "SONAR_TEST_LOCK_HELPER_WRITER"
	lockHelperCountEnv  = "SONAR_TEST_LOCK_HELPER_COUNT"
)

// TestApplyLockHelperProcess is the child side of
// TestApplyConcurrentProcessesLoseNothing. It does nothing unless that test
// started it. testenv gives every test binary its own HOME, so the parent's
// config directory comes in through the environment.
func TestApplyLockHelperProcess(t *testing.T) {
	home := os.Getenv(lockHelperHomeEnv)
	if home == "" {
		t.Skip("helper process for TestApplyConcurrentProcessesLoseNothing")
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writer, _ := strconv.Atoi(os.Getenv(lockHelperWriterEnv))
	count, _ := strconv.Atoi(os.Getenv(lockHelperCountEnv))
	for i := 0; i < count; i++ {
		if _, err := Apply(map[string]any{lockTestParent: map[string]any{lockTestKey(writer, i): i}}); err != nil {
			t.Fatalf("Apply: %v", err)
		}
	}
}

func TestApplyGivesUpOnAStuckHolder(t *testing.T) {
	tempHome(t)
	if _, err := Apply(map[string]any{"list": map[string]any{"sort": "port"}}); err != nil {
		t.Fatal(err)
	}
	old := lockTimeout
	lockTimeout = 100 * time.Millisecond
	t.Cleanup(func() { lockTimeout = old })

	// Another handle holds the lock and never lets go, as a stopped
	// `sonar config set` would.
	holder, err := os.OpenFile(lockPath(), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if err := filelock.TryLock(holder); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	_, err = Apply(map[string]any{"list": map[string]any{"sort": "pid"}})
	if err == nil {
		t.Fatal("Apply succeeded while another writer held the lock")
	}
	if !strings.Contains(err.Error(), lockPath()) {
		t.Errorf("error %q does not name the lock file", err)
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Errorf("Apply waited %s, want about %s", waited, lockTimeout)
	}
	m, _ := Map()
	if list, _ := m["list"].(map[string]any); list["sort"] != "port" {
		t.Errorf("list.sort = %v, want port: nothing should be written without the lock", list["sort"])
	}

	_ = filelock.Unlock(holder)
	if _, err := Apply(map[string]any{"list": map[string]any{"sort": "pid"}}); err != nil {
		t.Fatalf("Apply after the holder let go: %v", err)
	}
}

// A lock file left by `sudo sonar config set` is owned by root. It must not
// make every later write by the user fail.
func TestApplyWithALockFileItCannotWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not deny the owner on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes")
	}
	tempHome(t)
	if _, err := Apply(map[string]any{"list": map[string]any{"sort": "port"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockPath(), 0o444); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(map[string]any{"list": map[string]any{"sort": "pid"}}); err != nil {
		t.Fatalf("Apply with a read-only lock file: %v", err)
	}
}

func TestWriteTemplateForceKeepsABackup(t *testing.T) {
	tempHome(t)
	if _, err := Apply(map[string]any{"list": map[string]any{"sort": "pid"}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(Path())
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteTemplate(true); err != nil {
		t.Fatalf("WriteTemplate: %v", err)
	}
	bak, err := os.ReadFile(BackupPath())
	if err != nil {
		t.Fatalf("no backup after a forced template: %v", err)
	}
	if string(bak) != string(before) {
		t.Errorf("backup = %q, want the replaced config %q", bak, before)
	}
}

func TestReplaceWithTemplateMovesTheOldFileAside(t *testing.T) {
	dir := tempHome(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	broken := []byte("list: [unclosed\n")
	if err := os.WriteFile(Path(), broken, 0o644); err != nil {
		t.Fatal(err)
	}
	moved, err := ReplaceWithTemplate(".broken-test")
	if err != nil {
		t.Fatalf("ReplaceWithTemplate: %v", err)
	}
	if moved != Path()+".broken-test" {
		t.Errorf("moved to %s, want %s", moved, Path()+".broken-test")
	}
	if got, _ := os.ReadFile(moved); string(got) != string(broken) {
		t.Errorf("moved file = %q, want the broken config", got)
	}
	if got, _ := os.ReadFile(Path()); string(got) != template {
		t.Error("config is not the template after ReplaceWithTemplate")
	}
}
