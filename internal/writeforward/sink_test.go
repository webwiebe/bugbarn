package writeforward

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/queue"
)

func TestQueueSinkRefusesALogWithNoProject(t *testing.T) {
	q := &queueSink{}
	cases := []struct {
		name    string
		path    string
		headers map[string]string
		refused bool
	}{
		{"log without project", "/api/v1/logs", map[string]string{}, true},
		{"log with project", "/api/v1/logs", map[string]string{projectHeader: "svc"}, false},
		{"event without project", "/api/v1/events", map[string]string{}, false},
	}
	for _, c := range cases {
		if got := q.refuse(c.path, c.headers) != ""; got != c.refused {
			t.Errorf("%s: refused = %v, want %v", c.name, got, c.refused)
		}
	}
	if kindForPath("/api/v1/logs") != queue.KindLog {
		t.Fatal("test assumes /api/v1/logs is a log path")
	}
}

// The HTTP sink replays the whole request, so the writer resolves the project
// itself and nothing is refused at the door.
func TestHTTPSinkRefusesNothing(t *testing.T) {
	if reason := (&httpSink{}).refuse("/api/v1/logs", map[string]string{}); reason != "" {
		t.Errorf("refuse = %q, want none", reason)
	}
}

// An HTTP spool has no environment to stamp: the writer resolves it from the
// replayed key. Setting a resolver on it changes nothing and must not panic.
func TestSetEnvironmentResolverOnAnHTTPSpoolIsANoOp(t *testing.T) {
	sf := newTestSpool(t, "http://localhost:0")
	sf.SetEnvironmentResolver(func(context.Context, string) (string, error) { return "staging", nil })
	if _, ok := sf.sink.(*httpSink); !ok {
		t.Fatalf("sink = %T, want *httpSink", sf.sink)
	}
}

// Forward answers 400 for a log with no project when the spool drains to the
// queue, and spools it when it drains over HTTP.
func TestForwardAnswersTheSinksRefusal(t *testing.T) {
	post := func(sf *Spool) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/logs", strings.NewReader(`{"logs":[{"message":"m"}]}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		sf.Forward(rec, req)
		return rec.Code
	}
	queued, _ := newTestRedisForwarder(t)
	if got := post(queued); got != http.StatusBadRequest {
		t.Errorf("queue spool: status = %d, want 400", got)
	}
	if got := post(newTestSpool(t, "http://localhost:0")); got != http.StatusAccepted {
		t.Errorf("http spool: status = %d, want 202", got)
	}
}
