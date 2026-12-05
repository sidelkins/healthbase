// SPDX-License-Identifier: AGPL-3.0-or-later

package webui

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/sidelkins/healthbase/internal/clock"
)

// Login rate limits: failures within loginWindow.
const (
	loginWindow       = 15 * time.Minute
	maxFailuresPerKey = 5
	maxFailuresAll    = 50
	// maxConcurrentVerify bounds password checks in flight; an argon2id check
	// uses 64 MiB.
	maxConcurrentVerify = 2
)

// limiter counts failed logins per client and in total, and refuses
// attempts once either limit is reached until old failures age out.
type limiter struct {
	clock clock.Clock
	mu    sync.Mutex
	byKey map[string][]time.Time
	all   []time.Time
}

func newLimiter(clk clock.Clock) *limiter {
	return &limiter{clock: clk, byKey: map[string][]time.Time{}}
}

func prune(ts []time.Time, since time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(since) {
		i++
	}
	return ts[i:]
}

// allow reports whether key may try to log in, and if not, how long until
// it may.
func (l *limiter) allow(key string) (time.Duration, bool) {
	now := l.clock.Now()
	since := now.Add(-loginWindow)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.all = prune(l.all, since)
	ts := prune(l.byKey[key], since)
	if len(ts) == 0 {
		delete(l.byKey, key)
	} else {
		l.byKey[key] = ts
	}
	switch {
	case len(ts) >= maxFailuresPerKey:
		return ts[len(ts)-maxFailuresPerKey].Add(loginWindow).Sub(now), false
	case len(l.all) >= maxFailuresAll:
		return l.all[len(l.all)-maxFailuresAll].Add(loginWindow).Sub(now), false
	}
	return 0, true
}

func (l *limiter) fail(key string) {
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.byKey[key] = append(l.byKey[key], now)
	l.all = append(l.all, now)
}

// reset forgets key's failures after a successful login.
func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.byKey, key)
}

// clientKey identifies the client for rate limiting. Behind a reverse proxy
// on a private or loopback address, it is the address the proxy appended to
// X-Forwarded-For; otherwise the connection's address.
func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || (!addr.IsLoopback() && !addr.IsPrivate()) {
		return host
	}
	xff := r.Header.Values("X-Forwarded-For")
	if len(xff) == 0 {
		return host
	}
	parts := strings.Split(xff[len(xff)-1], ",")
	if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
		if a, err := netip.ParseAddr(last); err == nil {
			return a.String()
		}
	}
	return host
}
