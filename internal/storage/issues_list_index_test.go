package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func TestUseAllListIndexOnlyForTheUnfilteredAllProjectsList(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		filter       domain.IssueFilter
		allProjects  bool
		group        bool
		facetFilters int
		want         bool
	}{
		{"empty status", domain.IssueFilter{}, true, false, 0, true},
		{"status all", domain.IssueFilter{Status: "all"}, true, false, 0, true},
		{"status all with a query", domain.IssueFilter{Status: "all", Query: "x"}, true, false, 0, true},
		{"open is the open index", domain.IssueFilter{Status: "open"}, true, false, 0, false},
		{"resolved", domain.IssueFilter{Status: "resolved"}, true, false, 0, false},
		{"one project", domain.IssueFilter{Status: "all"}, false, false, 0, false},
		{"group", domain.IssueFilter{Status: "all"}, true, true, 0, false},
		{"facets", domain.IssueFilter{Status: "all"}, true, false, 1, false},
		{"first_seen sort", domain.IssueFilter{Status: "all", Sort: "first_seen"}, true, false, 0, false},
		{"event_count sort", domain.IssueFilter{Status: "all", Sort: "event_count"}, true, false, 0, false},
	}
	for _, tc := range cases {
		if got := newListShape(tc.filter, tc.allProjects, tc.group, tc.facetFilters).usesAllListIndex(); got != tc.want {
			t.Errorf("%s: usesAllListIndex = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The list without a status filter scanned the (project_id, fingerprint) index
// and sorted every issue in a temporary b-tree (1.1 to 4.1 s in the production
// traces after v0.236.406). The plan assertion fails when the hint or the index
// drifts from the order the list asks for.
func TestUnfilteredIssueListUsesLastSeenIndex(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := domain.WithProjectID(context.Background(), 0)
	for _, status := range []domain.IssueStatus{"", "all"} {
		filter := domain.IssueFilter{Status: status, Limit: 101, Lean: true}
		from := store.listIndexHint(ctx, "issues i LEFT JOIN projects p ON p.id = i.project_id", newListShape(filter, true, false, 0))
		if !strings.Contains(from, "INDEXED BY "+allListIndexName) {
			t.Fatalf("status %q: from clause %q does not name %s", status, from, allListIndexName)
		}
		plan := queryPlan(t, store, "EXPLAIN QUERY PLAN "+buildIssueListQuery(from, nil, newListShape(filter, true, false, 0).orderBy(), filter))
		if !strings.Contains(plan, "COVERING INDEX "+allListIndexName) && !strings.Contains(plan, "INDEX "+allListIndexName) {
			t.Fatalf("status %q: the list does not use %s.\nplan: %s", status, allListIndexName, plan)
		}
		if strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("status %q: the list still sorts in a temporary b-tree.\nplan: %s", status, plan)
		}
	}
}

// Results do not depend on the index, and a reader that runs before the writer
// has migrated to 00032 leaves the hint out instead of failing the query.
func TestUnfilteredIssueListOrderAndFallback(t *testing.T) {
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

	persistIssue(t, store, inAlpha, "first", at)
	persistIssue(t, store, inBeta, "second", at.Add(time.Hour))
	resolved := persistIssue(t, store, inBeta, "third", at.Add(2*time.Hour))
	if _, err := store.ResolveIssue(inBeta, resolved.ID); err != nil {
		t.Fatal(err)
	}
	persistIssue(t, store, inAlpha, "fourth", at.Add(3*time.Hour))

	want := "CountError: fourth|CountError: third|CountError: second|CountError: first"
	titles := func(status domain.IssueStatus) string {
		issues, err := store.ListIssuesFiltered(everything, domain.IssueFilter{Status: status, Limit: 101})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, i := range issues {
			out = append(out, i.Title)
		}
		return strings.Join(out, "|")
	}
	for _, status := range []domain.IssueStatus{"", "all"} {
		if got := titles(status); got != want {
			t.Fatalf("status %q with the index: %s, want %s", status, got, want)
		}
	}
	if !store.allListIndex.Load() {
		t.Fatal("the list never found " + allListIndexName)
	}

	if _, err := store.db.Exec("DROP INDEX " + allListIndexName); err != nil {
		t.Fatal(err)
	}
	store.allListIndex.Store(false)
	if got := titles("all"); got != want {
		t.Fatalf("without the index: %s, want %s", got, want)
	}
	if store.allListIndex.Load() {
		t.Fatal("a missing index was reported as present")
	}
}

// The unfiltered list reads these columns of an issue. A column missing from
// the index sends every row of the page to the table row and its overflow pages.
func TestLastSeenCoverIndexHoldsTheListColumns(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var def string
	if err := store.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?`, allListIndexName).Scan(&def); err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{
		"last_seen", "id", "project_id", "fingerprint", "title", "normalized_title", "exception_type",
		"status", "mute_mode", "resolved_at", "reopened_at", "last_regressed_at", "regression_count",
		"first_seen", "event_count", "issue_number", "first_release", "severity",
	} {
		if !strings.Contains(def, column) {
			t.Errorf("%s does not hold %q, so the list reads the table row", allListIndexName, column)
		}
	}
}

func TestUseProjectOpenIndexOnlyForTheOpenListOfOneProject(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		filter       domain.IssueFilter
		allProjects  bool
		group        bool
		facetFilters int
		want         bool
	}{
		{"one project, open", domain.IssueFilter{Status: "open"}, false, false, 0, true},
		{"all projects, open", domain.IssueFilter{Status: "open"}, true, false, 0, false},
		{"one project, all", domain.IssueFilter{Status: "all"}, false, false, 0, false},
		{"one project, resolved", domain.IssueFilter{Status: "resolved"}, false, false, 0, false},
		{"group", domain.IssueFilter{Status: "open"}, false, true, 0, false},
		{"facets", domain.IssueFilter{Status: "open"}, false, false, 1, false},
		{"first_seen sort", domain.IssueFilter{Status: "open", Sort: "first_seen"}, false, false, 0, false},
	}
	for _, tc := range cases {
		if got := newListShape(tc.filter, tc.allProjects, tc.group, tc.facetFilters).usesProjectOpenIndex(); got != tc.want {
			t.Errorf("%s: usesProjectOpenIndex = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The open list of one project sorted every open issue of the project in a
// temporary b-tree (547 ms for the query in a production trace on 11-30).
func TestProjectOpenIssueListUsesItsIndex(t *testing.T) {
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
	at := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	older := persistIssue(t, store, inAlpha, "older", at)
	persistIssue(t, store, inAlpha, "newer", at.Add(time.Hour))
	persistIssue(t, store, domain.WithProjectID(base, beta.ID), "elsewhere", at.Add(2*time.Hour))
	if _, err := store.db.Exec(`UPDATE issues SET status = 'regressed', regression_count = 1 WHERE fingerprint = ?`, older.Fingerprint); err != nil {
		t.Fatal(err)
	}

	filter := domain.IssueFilter{Status: "open", Limit: 101, Lean: true}
	from := store.listIndexHint(inAlpha, "issues i LEFT JOIN projects p ON p.id = i.project_id", newListShape(filter, false, false, 0))
	if !strings.Contains(from, "INDEXED BY "+projectOpenIndexName) {
		t.Fatalf("from clause %q does not name %s", from, projectOpenIndexName)
	}
	conds := []string{"i.project_id = ?", "i.status IN ('unresolved', 'regressed')"}
	plan := queryPlan(t, store, "EXPLAIN QUERY PLAN "+buildIssueListQuery(from, conds, newListShape(filter, false, false, 0).orderBy(), filter), alpha.ID)
	if !strings.Contains(plan, projectOpenIndexName) || strings.Contains(plan, "TEMP B-TREE") {
		t.Fatalf("the project open list does not read %s in order.\nplan: %s", projectOpenIndexName, plan)
	}

	issues, err := store.ListIssuesFiltered(inAlpha, domain.IssueFilter{Status: "open", Limit: 101})
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, i := range issues {
		titles = append(titles, i.Title)
	}
	if got := strings.Join(titles, "|"); got != "CountError: older|CountError: newer" {
		t.Fatalf("open list = %s, want the regressed issue first, then the newer one", got)
	}

	// A reader before the writer's migration has no index and leaves the hint out.
	if _, err := store.db.Exec("DROP INDEX " + projectOpenIndexName); err != nil {
		t.Fatal(err)
	}
	store.projectOpenIndex.Store(false)
	if _, err := store.ListIssuesFiltered(inAlpha, domain.IssueFilter{Status: "open", Limit: 101}); err != nil {
		t.Fatalf("list without the index: %v", err)
	}
}
