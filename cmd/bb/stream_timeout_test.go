package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A followed stream outlives the 30 s request timeout of the other commands:
// http.Client.Timeout covers reading the body, so it ended `bb logs -f` mid
// stream. The test shortens that timeout and streams past it.
func TestOpenStreamIsNotCutByTheRequestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		for i := 0; i < 4; i++ {
			_, _ = io.WriteString(w, "data: {}\n\n")
			fl.Flush()
			time.Sleep(150 * time.Millisecond)
		}
	}))
	t.Cleanup(srv.Close)

	c := &Client{base: srv.URL, http: &http.Client{Timeout: 250 * time.Millisecond}}
	body, err := c.openStream(context.Background(), "/api/v1/logs/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("stream cut after %d bytes: %v", len(data), err)
	}
	if got := len(data); got != 4*len("data: {}\n\n") {
		t.Fatalf("read %d bytes, want all four events", got)
	}
}
