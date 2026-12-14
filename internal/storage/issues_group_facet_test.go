package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

// A group view with a facet filter bound project_id = 0 in the facet subquery,
// so the list was empty whatever the group held.
func TestListIssuesFilteredGroupScopeAppliesFacetFilter(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	base := context.Background()
	alpha, err := store.CreateProject(base, "alpha", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	beta, err := store.CreateProject(base, "beta", "beta")
	if err != nil {
		t.Fatal(err)
	}
	outside, err := store.CreateProject(base, "outside", "outside")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	persist := func(project domain.Project, msg, host string) domain.Issue {
		t.Helper()
		pe := processedEventFrom(event.Event{
			ObservedAt: at, ReceivedAt: at.Add(time.Second), Severity: "ERROR", Message: msg,
			Exception: event.Exception{Type: "Error", Message: msg},
			Resource:  map[string]any{"host.name": host},
		})
		issue, _, _, _, err := store.PersistProcessedEvent(domain.WithProjectID(base, project.ID), pe)
		if err != nil {
			t.Fatal(err)
		}
		return issue
	}
	a1 := persist(alpha, "alpha on web-01", "web-01")
	persist(alpha, "alpha on web-02", "web-02")
	b1 := persist(beta, "beta on web-01", "web-01")
	persist(outside, "outside on web-01", "web-01")

	group := domain.WithProjectIDs(domain.WithProjectID(base, 0), []int64{alpha.ID, beta.ID})
	got, err := store.ListIssuesFiltered(group, domain.IssueFilter{Facets: map[string]string{"host.name": "web-01"}})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, issue := range got {
		ids[issue.ID] = true
	}
	if len(got) != 2 || !ids[a1.ID] || !ids[b1.ID] {
		t.Fatalf("group list with host.name=web-01 = %d issues %v, want the alpha and beta issues on web-01 only", len(got), ids)
	}
}
