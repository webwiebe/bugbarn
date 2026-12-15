package main

import (
	"context"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// digestMarkName is the scheduler_marks row of the weekly digest.
const digestMarkName = "weekly_digest"

// digestMarks keeps the weekly digest's last run in the database, so a writer
// restarted inside the digest hour does not send it again.
type digestMarks struct{ settings *storage.SettingsStore }

func (m digestMarks) LastRun(ctx context.Context) (time.Time, error) {
	return m.settings.SchedulerMark(ctx, digestMarkName)
}

func (m digestMarks) RecordRun(ctx context.Context, at time.Time) error {
	return m.settings.SetSchedulerMark(ctx, digestMarkName, at)
}
