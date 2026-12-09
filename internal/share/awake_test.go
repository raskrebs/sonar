package share

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/raskrebs/sonar/internal/daemon/rpc"
	"github.com/raskrebs/sonar/internal/tunnel"
)

// fakeAwake counts the holds taken and released.
type fakeAwake struct {
	mu       sync.Mutex
	taken    int
	released int
	err      error
}

func (f *fakeAwake) hold(context.Context) (func(), string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, "", f.err
	}
	f.taken++
	return func() {
		f.mu.Lock()
		f.released++
		f.mu.Unlock()
	}, "This machine is kept awake while the share is live.", nil
}

func (f *fakeAwake) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.taken, f.released
}

func awakeParams(port int) rpc.ShareCreateParams {
	p := createParams(port, ReachPublic)
	p.KeepAwake = true
	return p
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(what)
}

func TestKeepAwakeHoldsTheMachineUntilTheShareIsStopped(t *testing.T) {
	e := newEnv(t)
	awake := &fakeAwake{}
	e.m.keepAwake = awake.hold
	ctx := context.Background()

	share, notes, err := e.m.Create(ctx, committedSnapshot(3000, "acme", "", "web"), awakeParams(3000))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if taken, released := awake.counts(); taken != 1 || released != 0 {
		t.Fatalf("while live: taken %d, released %d; want 1, 0", taken, released)
	}
	if !share.KeepAwake || !e.m.List()[0].KeepAwake {
		t.Fatal("the share does not say it is keeping the machine awake")
	}
	if !strings.Contains(strings.Join(notes, " "), "awake") {
		t.Fatalf("nothing told the person the machine is kept awake: %q", notes)
	}

	if _, err := e.m.Stop(ctx, rpc.ShareStopParams{All: true}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "stopping the share did not let the machine sleep", func() bool {
		_, released := awake.counts()
		return released == 1
	})
}

func TestKeepAwakeEndsWhenTheServiceGoes(t *testing.T) {
	e := newEnv(t)
	e.dialer.end = tunnel.ErrServiceGone
	awake := &fakeAwake{}
	e.m.keepAwake = awake.hold

	if _, _, err := e.m.Create(context.Background(), committedSnapshot(3000, "acme", "", "web"), awakeParams(3000)); err != nil {
		t.Fatalf("create: %v", err)
	}
	waitFor(t, "the service going away left the machine held awake", func() bool {
		taken, released := awake.counts()
		return taken == 1 && released == 1
	})
}

func TestNoKeepAwakeUnlessAskedFor(t *testing.T) {
	e := newEnv(t)
	awake := &fakeAwake{}
	e.m.keepAwake = awake.hold

	if _, _, err := e.m.Create(context.Background(), committedSnapshot(3000, "acme", "", "web"),
		createParams(3000, ReachPublic)); err != nil {
		t.Fatalf("create: %v", err)
	}
	if taken, _ := awake.counts(); taken != 0 {
		t.Fatalf("held the machine awake %d times without being asked", taken)
	}
}

// A machine that cannot be held awake still gets its share, and is told so.
func TestKeepAwakeThatCannotBeHadIsANoteNotAFailure(t *testing.T) {
	e := newEnv(t)
	e.m.keepAwake = (&fakeAwake{err: errors.New("keeping awake works on macOS only")}).hold

	share, notes, err := e.m.Create(context.Background(), committedSnapshot(3000, "acme", "", "web"), awakeParams(3000))
	if err != nil {
		t.Fatalf("create failed over keep-awake: %v", err)
	}
	if share.URL == "" {
		t.Fatal("no URL")
	}
	if share.KeepAwake {
		t.Fatal("the share claims a hold it does not have, so the CLI would not warn")
	}
	if !strings.Contains(strings.Join(notes, " "), "macOS only") {
		t.Fatalf("the person was not told why the machine may sleep: %q", notes)
	}
}

// Sharing without --caf and then asking again with it adds the hold to the
// share already live, once.
func TestAskingAgainWithKeepAwakeHoldsTheLiveShare(t *testing.T) {
	e := newEnv(t)
	awake := &fakeAwake{}
	e.m.keepAwake = awake.hold
	ctx := context.Background()
	snap := committedSnapshot(3000, "acme", "", "web")

	if _, _, err := e.m.Create(ctx, snap, createParams(3000, ReachPublic)); err != nil {
		t.Fatal(err)
	}
	again, _, err := e.m.Create(ctx, snap, awakeParams(3000))
	if err != nil {
		t.Fatal(err)
	}
	if !again.KeepAwake {
		t.Fatal("asking again with --caf did not hold the machine awake")
	}
	if _, _, err := e.m.Create(ctx, snap, awakeParams(3000)); err != nil {
		t.Fatal(err)
	}
	if taken, _ := awake.counts(); taken != 1 {
		t.Fatalf("took %d holds for one share", taken)
	}
}

// StopAll is the daemon shutting down; the hold must not outlive it.
func TestShuttingDownReleasesTheHold(t *testing.T) {
	e := newEnv(t)
	// The daemon can exit while the tunnel is still closing, so the release
	// cannot wait for the tunnel to finish.
	e.dialer.linger = time.Second
	awake := &fakeAwake{}
	e.m.keepAwake = awake.hold
	if _, _, err := e.m.Create(context.Background(), committedSnapshot(3000, "acme", "", "web"), awakeParams(3000)); err != nil {
		t.Fatal(err)
	}
	e.m.StopAll()
	if _, released := awake.counts(); released != 1 {
		t.Fatal("the daemon stopping left the machine held awake")
	}
}
