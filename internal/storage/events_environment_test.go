package storage

import (
	"context"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestListRecentEventsByAttribute(t *testing.T) {
	t.Parallel()

	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, environment := range []string{"production", "testing"} {
		if _, _, _, _, err := store.PersistProcessedEvent(ctx, event.ProcessedEvent{
			Event: event.Event{
				ObservedAt: now, ReceivedAt: now, Severity: "ERROR", Message: "failed in " + environment,
				Attributes: map[string]any{"environment": environment},
			},
			Fingerprint: "env-" + environment, FingerprintMaterial: environment,
		}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := store.ListRecentEvents(ctx, 10, now.Add(-time.Minute), domain.LogAttrFilter{Key: "environment", Value: "testing"})
	if err != nil || len(got) != 1 || got[0].Message != "failed in testing" {
		t.Fatalf("filtered = %+v, %v", got, err)
	}
	if _, err := store.ListRecentEvents(ctx, 10, now, domain.LogAttrFilter{Value: "testing"}); err == nil {
		t.Fatal("an attribute filter without a key was accepted")
	}
}
