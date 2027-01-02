package monitors_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	monitorsvc "github.com/wiebe-xyz/bugbarn/internal/service/monitors"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// A check-in that waited in the write queue must not move a monitor back.
func TestACheckInOlderThanTheStoredOneChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := storage.Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	project, err := store.CreateProject(ctx, "geo", "geo")
	if err != nil {
		t.Fatal(err)
	}
	svc := monitorsvc.New(store.MonitorStore, nil)
	hour, newer := time.Hour, time.Date(2027, 1, 2, 6, 23, 0, 0, time.UTC)
	beat := func(status string, at time.Time) monitorsvc.CheckInResult {
		t.Helper()
		res, err := svc.CheckIn(ctx, project.ID, monitorsvc.CheckInInput{Slug: "job", Status: status, Interval: &hour, At: at})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	beat(domain.CheckInOK, newer)
	res := beat(domain.CheckInError, newer.Add(-time.Minute))
	if res.Monitor.State != domain.MonitorStateOK || !res.Monitor.LastCheckInAt.Equal(newer) {
		t.Fatalf("monitor after an older beat: %s at %v", res.Monitor.State, res.Monitor.LastCheckInAt)
	}
}
