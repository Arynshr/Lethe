package auth

import (
	"strings"
	"testing"
	"time"
)

func TestThrottle_BackoffDecaysAndIsBounded(t *testing.T) {
	now := time.Unix(0, 0)
	th := NewThrottle(func() time.Time { return now })
	for i := 0; i < 5; i++ {
		if err := th.Check("a", "s"); err != nil {
			t.Fatalf("blocked within free attempts: %d", i)
		}
		th.Fail("a", "s")
	}
	if th.Check("a", "s") != nil {
		t.Fatal("free attempts exhausted exactly at limit; next check still allowed")
	}
	th.Fail("a", "s") // 6th failure → 2s backoff
	if th.Check("a", "other") != ErrThrottled {
		t.Fatal("account must be throttled across sources")
	}
	now = now.Add(3 * time.Second)
	if th.Check("a", "s") != nil {
		t.Fatal("backoff must expire (no permanent lockout)")
	}
	now = now.Add(time.Hour)
	th.Fail("a", "s")
	if th.Check("a", "s") != nil {
		t.Fatal("old failures must decay")
	}
	th.Reset("a")
	for i := 0; i < 3*th.maxEntries; i++ {
		th.Fail(strings.Repeat("x", 1)+string(rune(i)), "s2")
	}
	if len(th.acct) > th.maxEntries {
		t.Fatal("throttle state unbounded")
	}
}

func TestWorkerToken_ShapeAndHash(t *testing.T) {
	raw, h, err := NewWorkerToken()
	if err != nil || len(raw) != workerTokenLen || !strings.HasPrefix(raw, "lw_") || len(h) != 32 {
		t.Fatalf("bad token: %v len=%d", err, len(raw))
	}
	if string(HashWorkerToken(raw)) != string(h) {
		t.Fatal("hash mismatch")
	}
}
