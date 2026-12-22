package auth

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The sign-in form is on the public internet, and a password check is the one
// endpoint where guessing pays. bcrypt makes a guess expensive, but expensive
// for this server rather than for whoever is guessing.
//
// Two keys are counted, because they answer different questions: the account
// name (someone working on one account) and the caller's address (someone
// trying many names). Both must be under the limit.
//
// The counts live in memory. Persisting them would turn every wrong guess into
// a database write, and all a restart gives away is one fresh window.
const (
	maxFailures   = 5
	failureWindow = 15 * time.Minute
)

type Throttle struct {
	mu   sync.Mutex
	seen map[string][]time.Time // recent attempts per key, oldest first
	now  func() time.Time
}

func NewThrottle() *Throttle {
	return &Throttle{seen: map[string][]time.Time{}, now: time.Now}
}

// Begin counts an attempt against every key and reports how long to wait if
// any of them is already at the limit (0 = go ahead). The attempt is counted
// before the password is checked, not after it fails: otherwise a hundred
// simultaneous guesses would all be let through before the first was recorded.
func (t *Throttle) Begin(keys ...string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if len(t.seen) > 10_000 { // names nobody has tried lately
		for k := range t.seen {
			t.recent(k, now)
		}
	}
	var wait time.Duration
	for _, k := range keys {
		if r := t.recent(k, now); len(r) >= maxFailures {
			// Until the oldest one ages out. A refused attempt is not counted,
			// so waiting is always enough.
			wait = max(wait, failureWindow-now.Sub(r[0]))
		}
	}
	if wait > 0 {
		return wait
	}
	for _, k := range keys {
		t.seen[k] = append(t.seen[k], now)
	}
	return 0
}

// Succeed forgets the keys: the credentials were right after all.
func (t *Throttle) Succeed(keys ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, k := range keys {
		delete(t.seen, k)
	}
}

func (t *Throttle) recent(k string, now time.Time) []time.Time {
	r := t.seen[k]
	for len(r) > 0 && now.Sub(r[0]) >= failureWindow {
		r = r[1:]
	}
	if len(r) == 0 {
		delete(t.seen, k)
		return nil
	}
	t.seen[k] = r
	return r
}

// ClientAddress is the caller's address as the tunnel reports it. Behind one
// the socket's peer is always the tunnel, which would put everybody in a
// single bucket.
func ClientAddress(r *http.Request) string {
	if v := r.Header.Get("CF-Connecting-IP"); v != "" {
		return v
	}
	if v, _, _ := strings.Cut(r.Header.Get("X-Forwarded-For"), ","); v != "" {
		return strings.TrimSpace(v)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
