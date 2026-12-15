package api

import (
	"net"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSlugify(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"My App":        "my-app",
		"  Foo  Bar  ":  "foo-bar",
		"a--b__c":       "a-b-c",
		"Trailing!!!":   "trailing",
		"!!!Leading":    "leading",
		"already-slug1": "already-slug1",
		"":              "",
	}
	for in, want := range cases {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPickLogBucket(t *testing.T) {
	t.Parallel()
	if _, err := pickLogBucket(time.Hour, time.Millisecond); err == nil {
		t.Error("a bucket under one second should be refused")
	}
	if _, err := pickLogBucket(1000*time.Hour, time.Minute); err == nil {
		t.Error("a bucket that gives more than the cap should be refused")
	}
	if got, err := pickLogBucket(time.Hour, time.Minute); err != nil || got != time.Minute {
		t.Errorf("requested bucket = %v, %v; want 1m, nil", got, err)
	}
	short, err := pickLogBucket(time.Hour, 0)
	if err != nil {
		t.Fatal(err)
	}
	long, err := pickLogBucket(365*24*time.Hour, 0)
	if err != nil {
		t.Fatal(err)
	}
	if long <= short {
		t.Errorf("a year (%v) should use a wider step than an hour (%v)", long, short)
	}
}

func TestClientIPTrustsForwardedForOnlyFromProxies(t *testing.T) {
	t.Parallel()
	_, proxy, err := net.ParseCIDR("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{authState: authState{trustedProxies: []*net.IPNet{proxy}}}

	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.1.2.3:5555"
	req.Header.Set("X-Forwarded-For", "203.0.113.9, 10.1.2.3")
	if got := s.clientIP(req); got != "203.0.113.9" {
		t.Errorf("trusted proxy: clientIP = %q, want the first forwarded address", got)
	}

	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := s.clientIP(req); got != "203.0.113.9" {
		t.Errorf("single forwarded address: clientIP = %q", got)
	}

	req.RemoteAddr = "198.51.100.7:5555"
	if got := s.clientIP(req); got != "198.51.100.7" {
		t.Errorf("untrusted peer: clientIP = %q, want its own address", got)
	}

	req.RemoteAddr = "no-port"
	if got := remoteHost(req.RemoteAddr); got != "no-port" {
		t.Errorf("remoteHost without a port = %q", got)
	}
}
