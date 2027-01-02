package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

// A project holds every environment; the live reads show the one asked for.
func TestLiveEventsByEnvironment(t *testing.T) {
	t.Parallel()

	srv, store := setupTestServer(t)
	now := time.Now().UTC()
	for _, environment := range []string{"production", "testing"} {
		if _, _, _, _, err := store.PersistProcessedEvent(context.Background(), event.ProcessedEvent{
			Event: event.Event{
				ObservedAt: now, ReceivedAt: now, Severity: "ERROR", Message: "failed in " + environment,
				Attributes: map[string]any{"environment": environment},
			},
			Fingerprint: "live-" + environment, FingerprintMaterial: environment,
		}); err != nil {
			t.Fatal(err)
		}
	}

	for query, want := range map[string]int{"": 2, "?environment=production": 1, "?environment=staging": 0} {
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/live/events"+query, nil))
		var list struct {
			Events []domain.Event `json:"events"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
			t.Fatalf("%q: %d %s", query, rr.Code, rr.Body.String())
		}
		if len(list.Events) != want {
			t.Fatalf("%q: %d events, want %d", query, len(list.Events), want)
		}
	}

	// The stream polls every 3 seconds; read it until the first poll has run.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	since := now.Add(-time.Hour).Format(time.RFC3339)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/events/stream?environment=testing&since="+since, nil)
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req.WithContext(ctx))
	body := rr.Body.String()
	if !strings.Contains(body, "failed in testing") || strings.Contains(body, "failed in production") {
		t.Fatalf("stream = %s", body)
	}
}
