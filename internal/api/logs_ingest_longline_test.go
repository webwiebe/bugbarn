package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// An NDJSON line over bufio's 64 KiB token limit is read like any other line,
// as long as the body stays under the body cap.
func TestServeLogsIngestNDJSONLongLine(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	server := NewServer(nil, store, nil)

	long := strings.Repeat("x", 100<<10)
	body := `{"level":"info","message":"before-long"}` + "\n" +
		`{"level":"info","message":"` + long + `"}` + "\n" +
		`{"level":"info","message":"after-long"}` + "\n"
	if rr := postLogs(t, server, "application/x-ndjson", body); rr.Code != http.StatusNoContent {
		t.Fatalf("long NDJSON line: got %d want 204 body=%q", rr.Code, rr.Body.String())
	}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs", nil)
	req = req.WithContext(domain.WithProjectID(req.Context(), 1))
	server.serveLogs(rr, req)
	for _, want := range []string{"before-long", "after-long"} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Fatalf("stored logs lack %q: %q", want, rr.Body.String())
		}
	}
}
