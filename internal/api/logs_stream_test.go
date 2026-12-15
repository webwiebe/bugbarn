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
func (r *syncRecorder) status() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.code
}
func (r *syncRecorder) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.body.String()
}

// noFlushWriter hides the Flusher of the recorder it wraps.
type noFlushWriter struct{ http.ResponseWriter }

func TestServeLogsStreamNeedsAFlusher(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	server := NewServer(nil, store, nil)

	rr := httptest.NewRecorder()
	server.serveLogsStream(noFlushWriter{rr}, httptest.NewRequest(http.MethodGet, "/api/v1/logs/stream", nil))

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("stream without a flusher: got %d want %d", rr.Code, http.StatusInternalServerError)
	}
}

// The tail reads the log store, so a reader sees what the writer persisted (the
// in-process hub of a reader never received anything, #row17 lead 2). Entries
// stored before the stream opened stay out; entries of another project too.
func TestServeLogsStreamTailsTheStore(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	server := NewServer(nil, store, nil)
	server.logTailEvery = 10 * time.Millisecond
	ctx := context.Background()

	other, err := store.CreateProject(ctx, "Other", "other")
	if err != nil {
		t.Fatal(err)
	}
	insert := func(projectID int64, msg string) {
		t.Helper()
		err := server.logs.Insert(ctx, []domain.LogEntry{{ProjectID: projectID, Level: "info", LevelNum: 30, Message: msg, ReceivedAt: time.Now().UTC()}})
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(1, "before the stream")

	reqCtx, cancel := context.WithCancel(domain.WithProjectID(ctx, 1))
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs/stream", nil).WithContext(reqCtx)
	rec := newSyncRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.serveLogsStream(rec, req)
	}()

	// The stream marks its start with the headers; entries stored before that stay out.
	for start := time.Now(); rec.status() != http.StatusOK; time.Sleep(time.Millisecond) {
		if time.Since(start) > 10*time.Second {
			t.Fatal("stream never opened")
		}
	}
	insert(other.ID, "another project")
	insert(1, "first live")
	insert(1, "second live")

	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(rec.text(), "second live") {
		if time.Now().After(deadline) {
			t.Fatalf("stream never delivered the entries; body=%q", rec.text())
		}
		time.Sleep(5 * time.Millisecond)
	}
	body := rec.text()
	if got := rec.header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", got)
	}
	if strings.Index(body, "first live") > strings.Index(body, "second live") {
		t.Fatalf("entries out of order: %q", body)
	}
	for _, unwanted := range []string{"before the stream", "another project"} {
		if strings.Contains(body, unwanted) {
			t.Fatalf("stream carried %q: %q", unwanted, body)
		}
	}

	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("handler did not return after the request context ended")
	}
}

// TestServeLogsIngestNDJSONLineTooLong covers the scanner error path: one line over the
// body cap is refused with 413.
func TestServeLogsIngestNDJSONLineTooLong(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	server := NewServer(nil, store, nil)

	body := `{"message":"` + strings.Repeat("a", 2<<20) + `"}` + "\n"
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/logs", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-ndjson")
	req = req.WithContext(domain.WithProjectID(req.Context(), 1))

	server.serveLogsIngest(rr, req, "")

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("line over the body cap: got %d want %d body=%q", rr.Code, http.StatusRequestEntityTooLarge, rr.Body.String())
	}
}
