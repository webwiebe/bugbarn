package storage

import (
	"context"
	"time"
)

const (
	severityBackfillBatch = 100
	severityBackfillPause = 200 * time.Millisecond
)

// backfillIssueSeverity fills issues.severity (migration 00029) for the issues
// that predate the column, a batch at a time, until none is left. Each batch is
// one short write on the single write connection, and the pause between batches
// leaves it free for ingest. The list reads the event for a row until this
// reaches it, so the list is correct throughout and fast once it is done.
// A row whose event has no severity gets the empty string: NULL means unvisited.
func (s *core) backfillIssueSeverity(ctx context.Context) error {
	for {
		n, err := s.backfillSeverityBatch(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(severityBackfillPause):
		}
	}
}

// backfillSeverityBatch sets the severity of up to severityBackfillBatch issues
// and returns how many it set.
func (s *core) backfillSeverityBatch(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx, `
UPDATE issues
SET severity = COALESCE(json_extract(representative_event_json, '$.severity'), '')
WHERE id IN (SELECT id FROM issues WHERE severity IS NULL ORDER BY id LIMIT ?)`,
		severityBackfillBatch)
	if err != nil {
		return 0, wrapErr(err, "backfill issue severity")
	}
	n, err := res.RowsAffected()
	return int(n), wrapErr(err, "backfill issue severity")
}
