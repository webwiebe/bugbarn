package main

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/config"
)

func TestNewHTTPServerServesTheAPIOnTheConfiguredAddress(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) })
	for _, selfReporting := range []bool{false, true} {
		server := newHTTPServer(config.Config{Addr: "127.0.0.1:0"}, api, selfReporting)
		if server.Addr != "127.0.0.1:0" {
			t.Errorf("addr = %q", server.Addr)
		}
		rec := httptest.NewRecorder()
		server.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		if rec.Code != http.StatusTeapot {
			t.Errorf("selfReporting=%v: status = %d, want the API's 418", selfReporting, rec.Code)
		}
	}
}

func TestListenReportsHowTheListenerEnded(t *testing.T) {
	server := &http.Server{Addr: "127.0.0.1:0", Handler: http.NotFoundHandler()}
	errCh := listen(server)
	_ = server.Close()
	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("listener ended with %v, want ErrServerClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("listener did not report its end")
	}
}

func TestFlushReportingWithNothingEnabledReturns(t *testing.T) {
	flushReporting(false, false, slog.Default())
}
