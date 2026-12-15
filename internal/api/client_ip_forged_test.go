package api

import (
	"net"
	"net/http/httptest"
	"sync"
	"time"
	"testing"
)

// The client sets the left part of X-Forwarded-For; each proxy appends the
// address it saw on the right. Behind trusted proxies the client is the
// rightmost entry no trusted proxy owns, so a forged prefix changes nothing.
func TestClientIPIgnoresAForgedForwardedPrefix(t *testing.T) {
	t.Parallel()
	_, proxies, _ := net.ParseCIDR("10.0.0.0/8")
	s := &Server{authState: authState{trustedProxies: []*net.IPNet{proxies}}}

	cases := []struct {
		name, xff, want string
	}{
		{"forged prefix", "1.2.3.4, 203.0.113.9, 10.0.0.2", "203.0.113.9"},
		{"another forged prefix", "5.6.7.8, 203.0.113.9, 10.0.0.2", "203.0.113.9"},
		{"two proxies", "203.0.113.9, 10.0.0.7, 10.0.0.2", "203.0.113.9"},
		{"only proxies", "10.0.0.7, 10.0.0.2", "10.0.0.1"},
		{"blank entries", "203.0.113.9, , 10.0.0.2", "203.0.113.9"},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = "10.0.0.1:4000"
		req.Header.Set("X-Forwarded-For", c.xff)
		if got := s.clientIP(req); got != c.want {
			t.Errorf("%s: clientIP(%q) = %q, want %q", c.name, c.xff, got, c.want)
		}
	}
}

// Requests from one address share one loginAttempt; run under -race.
func TestOverRateLimitIsSafeAcrossGoroutines(t *testing.T) {
	t.Parallel()
	s := &Server{}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				s.overRateLimit(&s.loginLimiter, "203.0.113.9", loginRateLimit)
			}
		}()
	}
	wg.Wait()
	if !s.overRateLimit(&s.loginLimiter, "203.0.113.9", loginRateLimit) {
		t.Fatal("1,601 hits in one window did not exceed the limit")
	}
}

func TestPurgeStaleAttemptsKeepsTheCurrentWindow(t *testing.T) {
	t.Parallel()
	var limiter sync.Map
	now := time.Now()
	limiter.Store("old", &loginAttempt{windowStart: now.Add(-2 * loginRateWindow)})
	limiter.Store("new", &loginAttempt{windowStart: now})
	purgeStaleAttempts(&limiter, now.Add(-loginRateWindow))
	if _, ok := limiter.Load("old"); ok {
		t.Error("the stale entry was kept")
	}
	if _, ok := limiter.Load("new"); !ok {
		t.Error("the current entry was dropped")
	}
}
