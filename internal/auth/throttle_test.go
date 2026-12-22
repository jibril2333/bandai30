package auth

import (
	"testing"
	"time"
)

func TestThrottle(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	th := NewThrottle()
	th.now = func() time.Time { return now }

	for i := range maxFailures {
		if w := th.Begin("user:rei", "addr:1"); w != 0 {
			t.Fatalf("attempt %d refused", i+1)
		}
		now = now.Add(time.Minute)
	}
	// The first attempt was five minutes ago, so the lock has ten left.
	if w := th.Begin("user:rei", "addr:2"); w != failureWindow-5*time.Minute {
		t.Errorf("same name from another address: wait %v", w)
	}
	if w := th.Begin("user:aki", "addr:1"); w == 0 {
		t.Error("same address, another name: let through")
	}
	if w := th.Begin("user:aki", "addr:2"); w != 0 {
		t.Error("the refused attempts were counted against unrelated keys")
	}
	now = now.Add(failureWindow - 5*time.Minute)
	if w := th.Begin("user:rei", "addr:2"); w != 0 {
		t.Errorf("still locked for %v after the wait it asked for", w)
	}
	th.Succeed("user:rei", "addr:2")
	for range maxFailures {
		if th.Begin("user:rei", "addr:2") != 0 {
			t.Fatal("signing in did not clear the count")
		}
	}
}
