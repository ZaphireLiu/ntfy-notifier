// Package netwatch reports local network changes and system resume events.
//
// A long-lived ntfy stream has no traffic besides a keepalive every 45s, so a
// laptop that wakes up from sleep, or roams from Wi-Fi to Ethernet, can sit on
// a dead socket until the subscription watchdog fires. Polling the local
// address table plus the wall clock is enough to notice both cases on every
// platform without taking a dependency on OS event APIs.
package netwatch

import (
	"context"
	"net"
	"sort"
	"strings"
	"time"
)

// DefaultInterval is how often Watch compares local addresses.
const DefaultInterval = 5 * time.Second

// Watch signals on the returned channel when the local address set changes or
// the machine looks like it just resumed from sleep. Signals are coalesced:
// at most one is emitted per interval. The channel is closed when ctx is done.
func Watch(ctx context.Context, interval time.Duration) <-chan struct{} {
	return watch(ctx, interval, time.Now, localAddresses)
}

func watch(ctx context.Context, interval time.Duration, now func() time.Time, snapshot func() string) <-chan struct{} {
	if interval <= 0 {
		interval = DefaultInterval
	}
	out := make(chan struct{}, 1)
	// Take the baseline before starting the goroutine so a change that happens
	// right after watch() returns is still noticed.
	last := snapshot()
	lastTick := now()
	lastEmit := lastTick
	go func() {
		defer close(out)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}

			cur := now()
			elapsed := cur.Sub(lastTick)
			// time.Sub prefers the monotonic clock, which may or may not
			// advance across a suspend. The wall clock always does, so take
			// whichever is larger.
			if wall := cur.Unix() - lastTick.Unix(); wall > 0 && time.Duration(wall)*time.Second > elapsed {
				elapsed = time.Duration(wall) * time.Second
			}
			lastTick = cur

			suspended := elapsed > 3*interval
			changed := false
			if fp := snapshot(); fp != last {
				last = fp
				changed = true
			}
			if !changed && !suspended {
				continue
			}
			// A single change often produces a burst (address removed, then
			// added, then the route settled). Coalesce them.
			if cur.Sub(lastEmit) < interval {
				continue
			}
			lastEmit = cur
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	return out
}

// localAddresses renders a stable fingerprint of the up, non-loopback
// interface addresses. Link-local addresses are included on purpose: a cable
// being unplugged rewrites them to 169.254.x and is worth reporting.
func localAddresses() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "error:" + err.Error()
	}
	parts := make([]string, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		list := make([]string, 0, len(addrs))
		for _, addr := range addrs {
			list = append(list, addr.String())
		}
		sort.Strings(list)
		parts = append(parts, iface.Name+"|"+strings.Join(list, ","))
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}
