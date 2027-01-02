package storage

import (
	"context"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestSurfaceActivityByEnvironment(t *testing.T) {
	t.Parallel()

	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, seen := range []struct{ surface, environment string }{{"mcp", "production"}, {"web", "testing"}} {
		if _, _, _, _, err := store.PersistProcessedEvent(ctx, event.ProcessedEvent{
			Event: event.Event{
				ObservedAt: now, ReceivedAt: now, Severity: "ERROR", Message: seen.surface,
				Attributes: map[string]any{"environment": seen.environment, "surface": seen.surface},
			},
			Fingerprint: seen.surface, FingerprintMaterial: seen.surface,
		}); err != nil {
			t.Fatal(err)
		}
	}

	for environment, want := range map[string]int{"": 2, "testing": 1, "staging": 0} {
		got, err := store.SurfaceActivity(domain.WithEnvironment(ctx, environment), store.defaultProjectID, now)
		if err != nil || len(got) != want {
			t.Fatalf("environment %q: %+v (%v), want %d surfaces", environment, got, err, want)
		}
	}
}
