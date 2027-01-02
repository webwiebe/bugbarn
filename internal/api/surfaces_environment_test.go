package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestSurfacesByEnvironment(t *testing.T) {
	t.Parallel()

	srv, store := setupTestServer(t)
	now := time.Now().UTC()
	if _, _, _, _, err := store.PersistProcessedEvent(t.Context(), event.ProcessedEvent{
		Event: event.Event{
			ObservedAt: now, ReceivedAt: now, Severity: "ERROR", Message: "boom",
			Attributes: map[string]any{"environment": "testing", "surface": "mcp"},
		},
		Fingerprint: "surface", FingerprintMaterial: "surface",
	}); err != nil {
		t.Fatal(err)
	}

	for query, listed := range map[string]bool{"": true, "?environment=testing": true, "?environment=production": false} {
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/surfaces"+query, nil))
		if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), `"mcp"`) != listed {
			t.Fatalf("%q: %d %s", query, rr.Code, rr.Body.String())
		}
	}
}
