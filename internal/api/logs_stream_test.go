package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/logstream"
)

// syncRecorder is a ResponseWriter and Flusher whose body can be read while the
// handler is still writing to it.
type syncRecorder struct {
	mu     sync.Mutex
	header http.Header
	code   int
	body   strings.Builder
}

func newSyncRecorder() *syncRecorder { return &syncRecorder{header: http.Header{}} }

func (r *syncRecorder) Header() http.Header { return r.header }
func (r *syncRecorder) WriteHeader(code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.code = code
}
func (r *syncRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.Write(p)
}
func (r *syncRecorder) Flush() {}
func (r *syncRecorder) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.String()
}

// noFlushWriter hides the Flusher of the recorder it wraps.
type noFlushWriter struct{ http.ResponseWriter }

func TestServeLogsStreamWithoutHub(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	server := NewServer(nil, store, nil)

	rr := httptest.NewRecorder()
	server.serveLogsStream(rr, httptest.NewRequest(http.MethodGet, "/api/v1/logs/stream", nil))

	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("stream without a hub: got %d want %d", rr.Code, http.StatusServiceUnavailable)
	}
}

func TestServeLogsStreamNeedsAFlusher(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	server := NewServer(nil, store, nil)
	server.SetLogHub(logstream.NewHub())

	rr := httptest.NewRecorder()
	server.serveLogsStream(noFlushWriter{rr}, httptest.NewRequest(http.MethodGet, "/api/v1/logs/stream", nil))

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("stream without a flusher: got %d want %d", rr.Code, http.StatusInternalServerError)
	}
}

// TestServeLogsStreamSendsPublishedEntries publishes an entry the encoder cannot
// marshal and then a good one: the stream skips the first and delivers the second.
func TestServeLogsStreamSendsPublishedEntries(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	server := NewServer(nil, store, nil)
	hub := logstream.NewHub()
	server.SetLogHub(hub)

	ctx, cancel := context.WithCancel(domain.WithProjectID(context.Background(), 7))
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs/stream", nil).WithContext(ctx)
	rec := newSyncRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		server.serveLogsStream(rec, req)
	}()

	bad := domain.LogEntry{ID: 1, ProjectID: 7, Message: "bad", Data: map[string]any{"c": make(chan int)}}
	good := domain.LogEntry{ID: 2, ProjectID: 7, Level: "info", Message: "hello stream"}

	// The handler subscribes after it wrote the headers, so publish until it shows up.
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(rec.text(), "hello stream") {
		if time.Now().After(deadline) {
			t.Fatalf("stream never delivered the entry; body=%q", rec.text())
		}
		hub.Publish(7, bad)
		hub.Publish(7, good)
		time.Sleep(5 * time.Millisecond)
	}

	if got := rec.header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", got)
	}
	if strings.Contains(rec.text(), `"message":"bad"`) {
		t.Fatalf("the unmarshalable entry reached the stream: %q", rec.text())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("handler did not return after the request context ended")
	}
}

// TestServeLogsIngestNDJSONLineTooLong covers the scanner error path: one line over the
// scanner's token limit, under the body cap.
func TestServeLogsIngestNDJSONLineTooLong(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	server := NewServer(nil, store, nil)

	body := `{"message":"` + strings.Repeat("a", 200<<10) + `"}` + "\n"
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/logs", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-ndjson")
	req = req.WithContext(domain.WithProjectID(req.Context(), 1))

	server.serveLogsIngest(rr, req, "")

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("line over the scanner limit: got %d want %d body=%q", rr.Code, http.StatusBadRequest, rr.Body.String())
	}
}
