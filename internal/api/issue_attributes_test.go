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

// One issue holds events of many sources; one source is found by filter and by count.
func TestIssueEventsByAttribute(t *testing.T) {
	t.Parallel()

	srv, store := setupTestServer(t)
	base := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	var issueID string
	for i, source := range []string{"a", "b", "b", "c c=1"} {
		at := base.Add(time.Duration(i) * time.Minute)
		issue, _, _, _, err := store.PersistProcessedEvent(context.Background(), event.ProcessedEvent{
			Event: event.Event{
				ObservedAt: at, ReceivedAt: at, Severity: "WARN", Message: "source timed out",
				Attributes: map[string]any{"source": source},
			},
			Fingerprint: "api-attributes-fingerprint", FingerprintMaterial: "source timed out",
		})
		if err != nil {
			t.Fatal(err)
		}
		issueID = issue.ID
	}

	get := func(path string, want int, into any) {
		t.Helper()
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/issues/"+path, nil))
		if rr.Code != want {
			t.Fatalf("%s: status = %d (body: %s)", path, rr.Code, rr.Body.String())
		}
		if into != nil {
			if err := json.Unmarshal(rr.Body.Bytes(), into); err != nil {
				t.Fatal(err)
			}
		}
	}

	var list struct {
		Events []domain.Event `json:"events"`
	}
	for query, want := range map[string]int{
		"attr=source%3Db": 2, "attr=source%3Dc+c%3D1": 1, "attr=source%3Dzz": 0,
		"attr=source%3Db&attr=source%3Da": 0, "": 4,
	} {
		get(issueID+"/events?"+query, http.StatusOK, &list)
		if len(list.Events) != want {
			t.Fatalf("%q: %d events, want %d", query, len(list.Events), want)
		}
	}
	get(issueID+"/events?attr=source", http.StatusBadRequest, nil)

	var summary domain.IssueAttributeSummary
	get(issueID+"/attributes", http.StatusOK, &summary)
	if summary.Examined != 4 || summary.Sampled || len(summary.Attributes) != 2 {
		t.Fatalf("summary = %+v", summary)
	}
	source, kind := summary.Attributes[0], summary.Attributes[1]
	if source.Distinct != 3 || source.Values[0].Value != "b" || source.Values[0].Events != 2 {
		t.Fatalf("source = %+v", source)
	}
	if kind.Key != "kind" || kind.Distinct != 0 || len(kind.Values) != 0 {
		t.Fatalf("kind = %+v", kind)
	}
	get(issueID+"/attributes?key=a&key=b&key=c&key=d&key=e&key=f", http.StatusBadRequest, nil)
	get(issueID+"/attributes?key=", http.StatusBadRequest, nil)
	get("NOPE-999/attributes", http.StatusNotFound, nil)
}
