package bugbarn

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// flush must wait for the event the worker already took off the queue: an
// empty queue with a send in progress is not flushed.
func TestFlushWaitsForTheInFlightSend(t *testing.T) {
	arrived := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-release
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock) // runs before srv.Close, so a failing run does not hang

	tr := newTransport("key", srv.URL, "", 8)
	if !tr.enqueue(envelope{Body: "boom"}) {
		t.Fatal("enqueue refused")
	}
	<-arrived

	if tr.flush(100 * time.Millisecond) {
		t.Fatal("flush reported done while the send was still in progress")
	}
	unblock()
	if !tr.flush(2 * time.Second) {
		t.Fatal("flush did not finish after the send completed")
	}
}
