package bugbarn

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// A capture that fetched the transport before Shutdown or Init replaced it
// reaches enqueue after the queue is closed. That used to panic with
// "send on closed channel" in the caller's goroutine.
func TestEnqueueAfterShutdownRefusesInsteadOfPanicking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }))
	defer srv.Close()

	tr := newTransport("key", srv.URL, "", 4)
	if !tr.shutdown(time.Second) {
		t.Fatal("shutdown did not finish")
	}
	if tr.enqueue(buildMessageEnvelope("late", captureOpts{attributes: map[string]any{}})) {
		t.Fatal("enqueue after shutdown reported the event as queued")
	}
	if !tr.shutdown(time.Second) {
		t.Fatal("a second shutdown must be a no-op that reports done")
	}
}

func TestCapturesRacingShutdownNeverPanic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }))
	defer srv.Close()

	for i := 0; i < 50; i++ {
		tr := newTransport("key", srv.URL, "", 8)
		var wg sync.WaitGroup
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for n := 0; n < 20; n++ {
					tr.enqueue(buildMessageEnvelope("racing", captureOpts{attributes: map[string]any{}}))
				}
			}()
		}
		tr.shutdown(time.Second)
		wg.Wait()
	}
}
