package netwatch

import (
	"context"
	"sync"
	"testing"
	"time"
)

// fakeClock advances in real time plus a manually controlled offset, so the
// watcher's ticker and the clock stay in step unless a test asks otherwise.
type fakeClock struct {
	mu       sync.Mutex
	base     time.Time
	realBase time.Time
	offset   time.Duration
}

func newFakeClock() *fakeClock {
	base := time.Unix(1_700_000_000, 0)
	return &fakeClock{base: base, realBase: time.Now()}
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.base.Add(time.Since(c.realBase)).Add(c.offset)
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.offset += d
	c.mu.Unlock()
}

type fakeAddrs struct {
	mu  sync.Mutex
	val string
}

func (a *fakeAddrs) get() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.val
}

func (a *fakeAddrs) set(v string) {
	a.mu.Lock()
	a.val = v
	a.mu.Unlock()
}

func recv(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case _, ok := <-ch:
		if !ok {
			t.Fatal("channel closed, want a signal")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a change signal")
	}
}

func TestWatchSignalsAddressChange(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clock := newFakeClock()
	addrs := &fakeAddrs{val: "eth0|10.0.0.1/24"}
	ch := watch(ctx, 20*time.Millisecond, clock.now, addrs.get)

	// The first interval only establishes the baseline.
	addrs.set("eth0|10.0.0.2/24")
	clock.advance(25 * time.Millisecond)
	recv(t, ch)
}

func TestWatchSignalsResumeFromSleep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clock := newFakeClock()
	addrs := &fakeAddrs{val: "eth0|10.0.0.1/24"}
	ch := watch(ctx, 20*time.Millisecond, clock.now, addrs.get)

	// Addresses are unchanged; only the wall clock jumps, which is what a
	// suspend looks like.
	clock.advance(30 * time.Minute)
	recv(t, ch)
}

func TestWatchIgnoresStableNetwork(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clock := newFakeClock()
	addrs := &fakeAddrs{val: "eth0|10.0.0.1/24"}
	ch := watch(ctx, 20*time.Millisecond, clock.now, addrs.get)

	time.Sleep(120 * time.Millisecond)
	select {
	case <-ch:
		t.Fatal("unexpected signal on a stable network")
	default:
	}
}

func TestWatchCoalescesBursts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	clock := newFakeClock()
	addrs := &fakeAddrs{val: "eth0|10.0.0.1/24"}
	ch := watch(ctx, 30*time.Millisecond, clock.now, addrs.get)

	for i := 0; i < 5; i++ {
		addrs.set("eth0|10.0.0." + string(rune('2'+i)) + "/24")
		time.Sleep(5 * time.Millisecond)
	}
	recv(t, ch)
	select {
	case <-ch:
		t.Fatal("burst was not coalesced")
	case <-time.After(60 * time.Millisecond):
	}
}

func TestWatchClosesOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	clock := newFakeClock()
	addrs := &fakeAddrs{val: "eth0|10.0.0.1/24"}
	ch := watch(ctx, 20*time.Millisecond, clock.now, addrs.get)
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("received a signal instead of a close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channel was not closed after cancel")
	}
}
