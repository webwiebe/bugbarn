package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// A list without a project filter must read the issues in index order. The
// plan assertion fails when the query and the index expression drift apart, or
// when the query falls back to sorting every open issue.
func TestOpenIssueListUsesOrderIndex(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	filter := domain.IssueFilter{Status: "open", Limit: 101}
	if !newListShape(filter, true, false, 0).usesOpenOrderIndex() {
		t.Fatal("the all-projects open list does not use the index")
	}
	sql := buildIssueListQuery(
		"issues i INDEXED BY "+openOrderIndexName+" LEFT JOIN projects p ON p.id = i.project_id",
		[]string{"i.status IN ('unresolved', 'regressed')"},
		newListShape(filter, true, false, 0).orderBy(), filter)
	plan := queryPlan(t, store, "EXPLAIN QUERY PLAN "+sql)
	if !strings.Contains(plan, openOrderIndexName) {
		t.Fatalf("the open list does not use "+openOrderIndexName+".\nplan: %s", plan)
	}
	if strings.Contains(plan, "TEMP B-TREE") {
		t.Errorf("the open list still sorts in a temporary b-tree.\nplan: %s", plan)
	}
}

func TestStatusCountWithoutProjectUsesCoveringIndex(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	plan := queryPlan(t, store, "EXPLAIN QUERY PLAN "+issueStatusCountsSQL(nil))
	if !strings.Contains(plan, "COVERING INDEX idx_issues_status_regression") {
		t.Fatalf("the all-projects count does not read idx_issues_status_regression.\nplan: %s", plan)
	}
}

func TestUseOpenOrderIndexOnlyForTheDefaultAllProjectsOpenList(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		filter       domain.IssueFilter
		allProjects  bool
		group        bool
		facetFilters int
		want         bool
	}{
		{"all projects, open", domain.IssueFilter{Status: "open"}, true, false, 0, true},
		{"explicit last_seen sort", domain.IssueFilter{Status: "open", Sort: "last_seen"}, true, false, 0, true},
		{"one project", domain.IssueFilter{Status: "open"}, false, false, 0, false},
		{"group scope", domain.IssueFilter{Status: "open"}, true, true, 0, false},
		{"facet filter", domain.IssueFilter{Status: "open"}, true, false, 1, false},
		{"first_seen sort", domain.IssueFilter{Status: "open", Sort: "first_seen"}, true, false, 0, false},
		{"event_count sort", domain.IssueFilter{Status: "open", Sort: "event_count"}, true, false, 0, false},
		{"resolved", domain.IssueFilter{Status: "resolved"}, true, false, 0, false},
		{"regressed", domain.IssueFilter{Status: "regressed"}, true, false, 0, false},
		{"all statuses", domain.IssueFilter{}, true, false, 0, false},
	}
	for _, tc := range cases {
		if got := newListShape(tc.filter, tc.allProjects, tc.group, tc.facetFilters).usesOpenOrderIndex(); got != tc.want {
			t.Errorf("%s: usesOpenOrderIndex = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The all-projects open list puts regressed issues first, then the newest, with
// the index and without it (a reader that runs ahead of the writer's migration).
func TestAllProjectsOpenListOrder(t *testing.T) {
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
	inAlpha := domain.WithProjectID(base, alpha.ID)
	inBeta := domain.WithProjectID(base, beta.ID)
	everything := domain.WithProjectID(base, 0)
	at := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)

	oldest := persistIssue(t, store, inAlpha, "oldest", at)
	persistIssue(t, store, inBeta, "middle", at.Add(time.Hour))
	persistIssue(t, store, inAlpha, "newest", at.Add(2*time.Hour))
	resolved := persistIssue(t, store, inBeta, "resolved", at.Add(3*time.Hour))
	if _, err := store.ResolveIssue(inBeta, resolved.ID); err != nil {
		t.Fatal(err)
	}
	// oldest is regressed, so it leads although it is not the newest.
	if _, err := store.db.Exec(`UPDATE issues SET status = 'regressed', regression_count = 1 WHERE fingerprint = ?`, oldest.Fingerprint); err != nil {
		t.Fatal(err)
	}

	titles := func() []string {
		issues, err := store.ListIssuesFiltered(everything, domain.IssueFilter{Status: "open", Limit: 101})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, i := range issues {
			out = append(out, i.Title)
		}
		return out
	}
	want := []string{"CountError: oldest", "CountError: newest", "CountError: middle"}
	check := func(label string) {
		t.Helper()
		got := titles()
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("%s: open list = %v, want %v", label, got, want)
		}
	}

	check("with the index")
	if !store.openOrderIndex.Load() {
		t.Fatal("the list never found " + openOrderIndexName)
	}

	// A writer that has not run 00031 yet has the 00030 index, one that has not
	// run 00030 has the legacy one. 00033 dropped both, so the test recreates them.
	for _, ddl := range []string{
		`CREATE INDEX ` + listOpenOrderIndexName + ` ON issues ((CASE WHEN status = 'regressed' THEN 0 ELSE 1 END),
			last_seen DESC, id DESC, first_release, severity) WHERE status IN ('unresolved', 'regressed')`,
		`CREATE INDEX ` + legacyOpenOrderIndexName + ` ON issues ((CASE WHEN status = 'regressed' THEN 0 ELSE 1 END),
			last_seen DESC, id DESC) WHERE status IN ('unresolved', 'regressed')`,
	} {
		if _, err := store.db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec("DROP INDEX " + openOrderIndexName); err != nil {
		t.Fatal(err)
	}
	store.openOrderIndex.Store(false)
	if got := store.openOrderIndexInUse(everything); got != listOpenOrderIndexName {
		t.Fatalf("index in use = %q, want %q", got, listOpenOrderIndexName)
	}
	check("with the 00030 index")
	if _, err := store.db.Exec("DROP INDEX " + listOpenOrderIndexName); err != nil {
		t.Fatal(err)
	}
	if got := store.openOrderIndexInUse(everything); got != legacyOpenOrderIndexName {
		t.Fatalf("index in use = %q, want the legacy %q", got, legacyOpenOrderIndexName)
	}
	check("with the legacy index")

	if _, err := store.db.Exec("DROP INDEX " + legacyOpenOrderIndexName); err != nil {
		t.Fatal(err)
	}
	check("without the index")
	if store.openOrderIndex.Load() {
		t.Fatal("a missing index was reported as present")
	}
}

// A list across projects loads every project's volume policy with one query.
func TestListIssuesPreloadsProjectLimits(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	base := context.Background()
	at := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	var ids []int64
	for i := range 3 {
		p, err := store.CreateProject(base, fmt.Sprintf("p%d", i), fmt.Sprintf("p%d", i))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ID)
		persistIssue(t, store, domain.WithProjectID(base, p.ID), "boom", at)
	}
	if _, err := store.db.Exec(`UPDATE projects SET sampling_mode = 'off' WHERE id = ?`, ids[1]); err != nil {
		t.Fatal(err)
	}
	store.limits = newLimitsCache() // drop what ingest cached

	if _, err := store.ListIssuesFiltered(domain.WithProjectID(base, 0), domain.IssueFilter{Status: "open"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, ok := store.limits.get(id); !ok {
			t.Errorf("project %d is not in the limits cache after the list", id)
		}
	}
	if got, _ := store.limits.get(ids[1]); got.Sampling != SamplingOff {
		t.Errorf("project %d sampling = %q, want off", ids[1], got.Sampling)
	}
}

// The open list reads these columns of an issue. When one is missing from the
// index, every row of the page reads the table row as well (3 page reads for 101
// rows against 1,020 in a test with 40 KB event blobs).
func TestOpenListIndexCoversTheListColumns(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var def string
	if err := store.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?`, openOrderIndexName).Scan(&def); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{
		"last_seen", "id", "project_id", "fingerprint", "title", "normalized_title", "exception_type",
		"status", "mute_mode", "resolved_at", "reopened_at", "last_regressed_at", "regression_count",
		"first_seen", "event_count", "issue_number", "first_release", "severity",
	} {
		if !strings.Contains(def, column) {
			t.Errorf("%s does not hold %q, so the list reads the table row", openOrderIndexName, column)
		}
	}
}
