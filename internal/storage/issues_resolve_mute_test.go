package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// Resolving or reopening an issue ends its mute. A "forever" mute used to stay on
// the row, so a resolved issue never regressed when the error came back.
func TestResolveAndReopenEndAForeverMute(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		close func(*Store, context.Context, string) error
	}{
		{"resolve", func(s *Store, ctx context.Context, id string) error { _, err := s.ResolveIssue(ctx, id); return err }},
		{"reopen", func(s *Store, ctx context.Context, id string) error { _, err := s.ReopenIssue(ctx, id); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			ctx := context.Background()
			at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

			issue := persistIssue(t, store, ctx, "mute then close", at)
			if _, err := store.MuteIssue(ctx, issue.ID, "forever"); err != nil {
				t.Fatal(err)
			}
			if err := tc.close(store, ctx, issue.ID); err != nil {
				t.Fatal(err)
			}
			got, err := store.GetIssue(ctx, issue.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.MuteMode != "" {
				t.Fatalf("mute mode after %s = %q, want none", tc.name, got.MuteMode)
			}
			if tc.name != "resolve" {
				return
			}
			persistIssue(t, store, ctx, "mute then close", at.Add(time.Hour))
			again, err := store.GetIssue(ctx, issue.ID)
			if err != nil {
				t.Fatal(err)
			}
			if again.Status == "resolved" || again.RegressionCount != 1 {
				t.Fatalf("after a new event status=%q regressions=%d, want a regression", again.Status, again.RegressionCount)
			}
		})
	}
}
