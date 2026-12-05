package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A request that outlives the shutdown deadline does not fail the shutdown.
func TestShutdownHTTPAcceptsARequestStillRunning(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	}))
	defer srv.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := http.Get(srv.URL); err == nil {
			_ = resp.Body.Close()
		}
	}()
	<-entered

	if err := shutdownHTTP(srv.Config, time.Millisecond, slog.Default()); err != nil {
		t.Errorf("shutdown: %v", err)
	}
	close(release)
	<-done
}
