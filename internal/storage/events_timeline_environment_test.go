package storage

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestErrorTimelineRowsByEnvironment(t *testing.T) {
	t.Parallel()

	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	persist := func(name string, attributes map[string]any) {
		t.Helper()
		if _, _, _, _, err := store.PersistProcessedEvent(ctx, event.ProcessedEvent{
			Event: event.Event{
				ObservedAt: now, ReceivedAt: now, Severity: "ERROR", Message: name, Attributes: attributes,
			},
			Fingerprint: name, FingerprintMaterial: name,
		}); err != nil {
			t.Fatal(err)
		}
	}
	persist("prod", map[string]any{"environment": "production"})
	persist("test", map[string]any{"environment": "testing"})
	persist("unnamed", nil)
	persist("before the column", map[string]any{"environment": "testing"})
	if _, err := store.db.ExecContext(ctx,
		`UPDATE events SET environment = NULL WHERE message = 'before the column'`); err != nil {
		t.Fatal(err)
	}

	// production: its own event and the one stored before the column existed.
	for environment, want := range map[string]int64{"": 4, "production": 2, "testing": 2, "staging": 1} {
		rows, err := store.ErrorTimelineRows(domain.WithEnvironment(ctx, environment), now.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		var got int64
		for _, r := range rows {
			got += r.Count
		}
		if got != want {
			t.Errorf("environment %q: %d events, want %d", environment, got, want)
		}
	}

	plan := queryPlan(t, store, `EXPLAIN QUERY PLAN SELECT project_id, substr(received_at, 1, 13), SUM(sample_weight)
FROM events INDEXED BY `+timelineEnvIndexName+`
WHERE received_at >= '' AND severity IN ('ERROR') AND (environment = 'x' OR environment IS NULL)
GROUP BY 1, 2`)
	if !strings.Contains(plan, "COVERING INDEX "+timelineEnvIndexName) {
		t.Fatalf("the filtered timeline reads the events table.\nplan: %s", plan)
	}
}
