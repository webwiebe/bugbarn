package storage

import (
	"context"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestIssueStatusCountsByEnvironment(t *testing.T) {
	t.Parallel()

	store := openTestStore(t)
	project, err := store.CreateProject(context.Background(), "web", "web")
	if err != nil {
		t.Fatal(err)
	}
	ctx := domain.WithProjectID(context.Background(), project.ID)
	now := time.Now().UTC()
	for _, seen := range []struct{ issue, environment string }{
		{"both", "production"}, {"both", "testing"}, {"test only", "testing"},
	} {
		if _, _, _, _, err := store.PersistProcessedEvent(ctx, event.ProcessedEvent{
			Event: event.Event{
				ObservedAt: now, ReceivedAt: now, Severity: "ERROR", Message: seen.issue,
				Attributes: map[string]any{"environment": seen.environment},
			},
			Fingerprint: seen.issue, FingerprintMaterial: seen.issue,
		}); err != nil {
			t.Fatal(err)
		}
	}

	for environment, want := range map[string]int{"": 2, "production": 1, "testing": 2, "staging": 0} {
		scoped := domain.WithEnvironment(ctx, environment)
		wantCounts(t, store, scoped, "environment "+environment, domain.IssueCounts{Open: want, All: want})
		filter := domain.IssueFilter{}
		if environment != "" {
			filter.Facets = map[string]string{AttributeEnvironmentFacetKey: environment}
		}
		listed, err := store.ListIssuesFiltered(scoped, filter)
		if err != nil || len(listed) != want {
			t.Fatalf("environment %q: list returns %d issues (%v), counter says %d", environment, len(listed), err, want)
		}
	}
}
