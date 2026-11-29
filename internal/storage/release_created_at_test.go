package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// A listed release carries the time it was recorded (#287). New rows store it
// explicitly; rows written before that hold SQLite's CURRENT_TIMESTAMP form.
func TestReleaseListCarriesCreatedAt(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	proj, err := store.CreateProject(ctx, "rel", "rel")
	if err != nil {
		t.Fatal(err)
	}
	ctx = domain.WithProjectID(ctx, proj.ID)

	before := time.Now().UTC().Add(-time.Second)
	if _, err := store.CreateRelease(ctx, domain.Release{Name: "v1", Environment: "production"}); err != nil {
		t.Fatal(err)
	}
	legacy, err := store.CreateRelease(ctx, domain.Release{Name: "v0", Environment: "production"})
	if err != nil {
		t.Fatal(err)
	}
	// A row from before created_at was written explicitly.
	if _, err := store.db.ExecContext(ctx, `UPDATE releases SET created_at = '2026-11-01 08:30:00' WHERE id = ?`, mustParseReleaseRow(t, legacy.ID)); err != nil {
		t.Fatal(err)
	}

	list, err := store.ListRecentReleases(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d releases, want 2", len(list))
	}
	for _, r := range list {
		if r.CreatedAt.IsZero() {
			t.Errorf("%s: created_at is the zero time", r.Name)
		}
		if r.Name == "v1" && r.CreatedAt.Before(before) {
			t.Errorf("v1 created_at %v is before the insert", r.CreatedAt)
		}
		if r.Name == "v0" && !r.CreatedAt.Equal(time.Date(2026, 11, 1, 8, 30, 0, 0, time.UTC)) {
			t.Errorf("v0 created_at = %v, want the stored 2026-11-01 08:30:00 UTC", r.CreatedAt)
		}
	}
}

func mustParseReleaseRow(t *testing.T, id string) int64 {
	t.Helper()
	n, err := parseID(releaseIDPrefix, id)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
