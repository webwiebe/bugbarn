package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

// The status tabs and the total count the selected environment only.
func TestIssueTotalsByEnvironment(t *testing.T) {
	t.Parallel()

	srv, store := setupTestServer(t)
	project, err := store.CreateProject(context.Background(), "web", "web")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, environment := range []string{"production", "testing", "testing-2"} {
		if _, _, _, _, err := store.PersistProcessedEvent(domain.WithProjectID(context.Background(), project.ID), event.ProcessedEvent{
			Event: event.Event{
				ObservedAt: now, ReceivedAt: now, Severity: "ERROR", Message: "failed in " + environment,
				Attributes: map[string]any{"environment": environment},
			},
			Fingerprint: environment, FingerprintMaterial: environment,
		}); err != nil {
			t.Fatal(err)
		}
	}

	type page struct {
		Counts      domain.IssueCounts `json:"counts"`
		Total       int                `json:"total"`
		Approximate bool               `json:"totalIsApproximate"`
	}
	for query, want := range map[string]int{"": 3, "&attributes.environment=production": 1} {
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/issues?project_slug=web"+query, nil))
		var got page
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
			t.Fatalf("%q: %d %s", query, rr.Code, rr.Body.String())
		}
		if got.Counts.All != want || got.Total != want || got.Approximate {
			t.Fatalf("%q: %+v, want %d exact", query, got, want)
		}
	}
}
