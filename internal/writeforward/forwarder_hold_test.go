package writeforward

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// closedAddr returns a loopback address nothing listens on.
func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func checkIn() *http.Request {
	return httptest.NewRequest(http.MethodPost, "/api/v1/monitors/w/check-ins", strings.NewReader(`{"status":"ok"}`))
}

// A check-in sent while the writer restarts reaches it once it listens again.
func TestForwardDetachedWaitsForARestartingWriter(t *testing.T) {
	addr := closedAddr(t)
	fwd := NewProxy("http://" + addr)
	fwd.redial = 5 * time.Millisecond

	got := make(chan string, 1)
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- string(body)
		w.WriteHeader(http.StatusOK)
	})}
	defer func() { _ = srv.Close() }()

	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fwd.ForwardDetached(rec, checkIn(), 5*time.Second)
	}()

	// The request holds a slot once its first dial has been refused.
	for len(fwd.held) == 0 {
		select {
		case <-done:
			t.Fatalf("answered %d without waiting for the writer", rec.Code)
		case <-time.After(time.Millisecond):
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()

	<-done
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	if body := <-got; body != `{"status":"ok"}` {
		t.Errorf("writer got body %q", body)
	}
}

func TestForwardDetachedGivesUpOnAWriterThatStaysDown(t *testing.T) {
	fwd := NewProxy("http://" + closedAddr(t))
	fwd.hold, fwd.redial = 30*time.Millisecond, 5*time.Millisecond

	rec := httptest.NewRecorder()
	fwd.ForwardDetached(rec, checkIn(), time.Second)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	if len(fwd.held) != 0 {
		t.Errorf("%d held slots not released", len(fwd.held))
	}
}

// With every slot taken, a further request is answered at once.
func TestForwardDetachedAnswersAtOnceWhenTheHoldIsFull(t *testing.T) {
	fwd := NewProxy("http://" + closedAddr(t))
	fwd.held = make(chan struct{})
	fwd.hold, fwd.redial = time.Hour, time.Hour

	rec := httptest.NewRecorder()
	fwd.ForwardDetached(rec, checkIn(), time.Second)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
}

// A reader that is shutting down waits for the check-in it holds.
//
// The forward stays held until the writer listens again, which the test does
// itself once it has seen the slot taken. It used to set a 50ms hold and poll for
// the slot, and under host load the hold ended between two polls (main
// pipeline 1678: "answered 503 without holding").
func TestWaitDetachedCoversAHeldCheckIn(t *testing.T) {
	addr := closedAddr(t)
	fwd := NewProxy("http://" + addr)
	fwd.redial = 5 * time.Millisecond

	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fwd.ForwardDetached(rec, checkIn(), 5*time.Second)
	}()
	for len(fwd.held) == 0 {
		select {
		case <-done:
			t.Fatalf("answered %d without holding", rec.Code)
		case <-time.After(time.Millisecond):
		}
	}

	expired, cancel := context.WithCancel(context.Background())
	cancel()
	if err := fwd.WaitDetached(expired); !errors.Is(err, context.Canceled) {
		t.Errorf("wait with an ended context: %v", err)
	}

	// The writer comes back: the held check-in is delivered and the wait ends.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})}
	defer func() { _ = srv.Close() }()
	go func() { _ = srv.Serve(ln) }()

	if err := fwd.WaitDetached(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-done
	if rec.Code != http.StatusOK {
		t.Errorf("held check-in answered %d, want 200", rec.Code)
	}
	if n := fwd.detached.Load(); n != 0 {
		t.Errorf("%d forwards still counted", n)
	}
}
