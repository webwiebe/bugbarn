package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestErrorTimelineByEnvironment(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	srv := NewServer(nil, store, nil)
	now := time.Now().UTC()
	for _, environment := range []string{"production", "testing"} {
		if _, _, _, _, err := store.PersistProcessedEvent(context.Background(), event.ProcessedEvent{
			Event: event.Event{
				ObservedAt: now, ReceivedAt: now, Severity: "ERROR", Message: "failed in " + environment,
				Attributes: map[string]any{"environment": environment},
			},
			Fingerprint: environment, FingerprintMaterial: environment,
		}); err != nil {
			t.Fatal(err)
		}
	}

	for query, want := range map[string]int64{"": 2, "&environment=testing": 1} {
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/events/timeline?range=24h"+query, nil))
		var got struct {
			Projects []struct {
				Total int64 `json:"total"`
			} `json:"projects"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
			t.Fatalf("%q: %d %s", query, rr.Code, rr.Body.String())
		}
		if len(got.Projects) != 1 || got.Projects[0].Total != want {
			t.Fatalf("%q: %s", query, rr.Body.String())
		}
	}
}
