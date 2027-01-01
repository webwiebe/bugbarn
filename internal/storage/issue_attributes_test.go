package storage

import (
	"context"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestIssueAttributesAndFilter(t *testing.T) {
	t.Parallel()
	store := openTestStore(t)
	ctx := context.Background()
	at := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	var issueID string
	for _, source := range []string{"a", "b", "b"} {
		at = at.Add(time.Minute)
		issue, _, _, _, err := store.PersistProcessedEvent(ctx, event.ProcessedEvent{
			Event: event.Event{
				ObservedAt: at, ReceivedAt: at, Message: "timed out",
				Attributes: map[string]any{"source.id": source},
			},
			Fingerprint: "storage-attributes", FingerprintMaterial: "timed out",
		})
		if err != nil {
			t.Fatal(err)
		}
		issueID = issue.ID
	}
	events := store.Domains().Events

	got, more, err := events.ListIssueEvents(ctx, issueID, 10, 0, domain.LogAttrFilter{Key: "source.id", Value: "b"})
	if err != nil || more || len(got) != 2 {
		t.Fatalf("filtered = %d, %v, %v", len(got), more, err)
	}
	if _, _, err := events.ListIssueEvents(ctx, issueID, 10, 0, domain.LogAttrFilter{}); err == nil {
		t.Fatal("want an error for an empty key")
	}

	summary, err := events.IssueAttributes(ctx, issueID, []string{"source.id"})
	if err != nil || summary.Examined != 3 || summary.Attributes[0].Distinct != 2 ||
		summary.Attributes[0].Values[0].Events != 2 || !summary.Attributes[0].Values[0].LastSeen.Equal(at) {
		t.Fatalf("summary = %+v, %v", summary, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := events.IssueAttributes(canceled, issueID, []string{"source.id"}); err == nil {
		t.Fatal("want an error on a canceled context")
	}
}
