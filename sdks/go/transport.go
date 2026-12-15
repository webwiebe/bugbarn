package bugbarn

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

type transport struct {
	apiKey      string
	endpoint    string
	projectSlug string
	queue       chan envelope
	queueMu     sync.RWMutex // held for reading by enqueue, for writing by the close of queue
	closed      bool         // queue is closed; guarded by queueMu
	done        chan struct{}
	client      *http.Client
	inflight    atomic.Int64 // events queued or being sent, and check-ins being delivered
	drops       *dropLog
}

func newTransport(apiKey, endpoint, projectSlug string, queueSize int) *transport {
	t := &transport{
		apiKey:      apiKey,
		endpoint:    endpoint,
		projectSlug: projectSlug,
		queue:       make(chan envelope, queueSize),
		done:        make(chan struct{}),
		client:      &http.Client{Timeout: 5 * time.Second},
		drops:       newDropLog(os.Stderr),
	}
	go t.run()
	return t
}

// enqueue queues an event without blocking. It reports false when the queue is
// full or already closed by shutdown: a capture can hold a transport that Init
// or Shutdown has replaced in the meantime.
func (t *transport) enqueue(env envelope) bool {
	t.queueMu.RLock()
	defer t.queueMu.RUnlock()
	if t.closed {
		return false
	}
	// Counted before the send: the worker may take the event off the queue at
	// once, and flush must not see an empty queue and no work in between.
	t.inflight.Add(1)
	select {
	case t.queue <- env:
		return true
	default:
		t.inflight.Add(-1)
		return false
	}
}

func (t *transport) run() {
	defer close(t.done)
	for env := range t.queue {
		if err := t.send(env); err != nil {
			t.drops.record("event", t.endpoint, err)
		}
		t.inflight.Add(-1)
	}
}

func (t *transport) flush(timeout time.Duration) bool {
	// Drain by sending a sentinel that closes after queue is empty.
	// Simple approach: close the queue and wait for done with timeout.
	// We can't close here (flush may be called multiple times).
	// Instead: create a ticker-based drain check.
	deadline := time.Now().Add(timeout)
	for {
		if t.idle() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (t *transport) shutdown(timeout time.Duration) bool {
	t.queueMu.Lock()
	if !t.closed {
		t.closed = true
		close(t.queue)
	}
	t.queueMu.Unlock()
	deadline := time.After(timeout)
	select {
	case <-t.done:
	case <-deadline:
		return false
	}
	for !t.idle() {
		select {
		case <-deadline:
			return false
		case <-time.After(5 * time.Millisecond):
		}
	}
	return true
}

// idle reports whether no event is queued or being sent and no check-in is being delivered. It is a counter and not a
// WaitGroup: a WaitGroup that is waited on while the count may rise from zero
// panics ("WaitGroup is reused before previous Wait has returned"), and a
// check-in can start at any time.
func (t *transport) idle() bool {
	return t.inflight.Load() == 0
}

func (t *transport) send(env envelope) error {
	body, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-BugBarn-Api-Key", t.apiKey)
	if t.projectSlug != "" {
		req.Header.Set("X-BugBarn-Project", t.projectSlug)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return checkResponse(resp.StatusCode)
}
