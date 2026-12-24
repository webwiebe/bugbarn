package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func TestIssueStatusCountsAreCachedUntilTheCountedColumnsChange(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	at := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	issue := persistIssue(t, store, ctx, "cached one", at)
	wantCounts(t, store, ctx, "first read", domain.IssueCounts{Open: 1, All: 1})
	before, ok := store.issueCountsVersion(ctx)
	if !ok {
		t.Fatal("no counts version")
	}

	// Another event of the same issue changes nothing that is counted.
	persistIssue(t, store, ctx, "cached one", at.Add(time.Minute))
	if after, _ := store.issueCountsVersion(ctx); after != before {
		t.Fatalf("version moved from %d to %d on a repeated event", before, after)
	}

	// Poison the cached entry to see that it is what the next call returns.
	for key, e := range store.statusCounts.entries {
		e.counts.All = 99
		store.statusCounts.entries[key] = e
	}
	wantCounts(t, store, ctx, "cached", domain.IssueCounts{Open: 1, All: 99})

	// Past the maximum age the counts are read again.
	for key, e := range store.statusCounts.entries {
		e.at = e.at.Add(-issueCountsMaxAge)
		store.statusCounts.entries[key] = e
	}
	wantCounts(t, store, ctx, "expired", domain.IssueCounts{Open: 1, All: 1})

	if _, err := store.ResolveIssue(ctx, issue.ID); err != nil {
		t.Fatal(err)
	}
	wantCounts(t, store, ctx, "after resolve", domain.IssueCounts{Resolved: 1, All: 1})

	persistIssue(t, store, ctx, "cached two", at)
	wantCounts(t, store, ctx, "after a new issue", domain.IssueCounts{Open: 1, Resolved: 1, All: 2})
}

func TestIssueStatusCountsWorkWithoutTheVersionTable(t *testing.T) {
	t.Parallel()

	store, err := open(filepath.Join(t.TempDir(), "bugbarn.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	for _, stmt := range []string{
		`DROP TRIGGER issue_counts_version_insert`,
		`DROP TRIGGER issue_counts_version_delete`,
		`DROP TRIGGER issue_counts_version_update`,
		`DROP TABLE issue_counts_version`,
	} {
		if _, err := store.db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	persistIssue(t, store, ctx, "uncached", time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC))
	wantCounts(t, store, ctx, "no version table", domain.IssueCounts{Open: 1, All: 1})
}

func TestIssueCountsCacheStaysBounded(t *testing.T) {
	t.Parallel()

	var c issueCountsCache
	for i := range issueCountsEntries + 1 {
		c.put(time.Duration(i).String(), issueCountsEntry{})
	}
	if len(c.entries) > issueCountsEntries {
		t.Fatalf("cache holds %d entries", len(c.entries))
	}
}
