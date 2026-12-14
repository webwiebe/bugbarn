package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

// The flattened projection used to insert every key of an event's payload with
// no cap, so one SDK that put an id in an attribute name grew issue_facets by a
// key per value, past the 50 keys a project may hold.
func TestEventPayloadKeysStayWithinTheProjectKeyCap(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := domain.WithProjectID(context.Background(), store.DefaultProjectID())

	attributes := map[string]any{}
	for i := 0; i < 80; i++ {
		attributes[fmt.Sprintf("flag_%02d", i)] = "on"
	}
	_, _, _, _, err = store.PersistProcessedEvent(ctx, processedEventFrom(event.Event{
		ObservedAt: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC),
		ReceivedAt: time.Date(2026, 12, 14, 12, 0, 1, 0, time.UTC),
		Severity:   "ERROR",
		Message:    "many attributes",
		Exception:  event.Exception{Type: "Error", Message: "many attributes"},
		Attributes: attributes,
		Resource:   map[string]any{"host.name": "web-01", "deployment.environment": "production"},
	}))
	if err != nil {
		t.Fatal(err)
	}

	keys, err := store.ListFacetKeys(ctx, store.DefaultProjectID())
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) > maxFacetKeysPerProject {
		t.Fatalf("issue_facets holds %d keys for the project, the cap is %d", len(keys), maxFacetKeysPerProject)
	}
	has := map[string]bool{}
	for _, k := range keys {
		has[k] = true
	}
	for _, want := range []string{"host.name", "environment", "severity"} {
		if !has[want] {
			t.Errorf("curated key %q was crowded out by payload keys: %v", want, keys)
		}
	}
}

// The pair lookup that lets an issue skip the caps runs on the primary key.
func TestIssueFacetCarriedLookupUsesThePrimaryKey(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	plan := queryPlan(t, store,
		`EXPLAIN QUERY PLAN SELECT EXISTS(SELECT 1 FROM issue_facets WHERE project_id = ? AND facet_key = ? AND facet_value = ? AND issue_id = ?)`,
		1, "k", "v", 1)
	if !strings.Contains(plan, "COVERING INDEX") && !strings.Contains(plan, "PRIMARY KEY") {
		t.Fatalf("pair lookup does not use an index search:\n%s", plan)
	}
}
