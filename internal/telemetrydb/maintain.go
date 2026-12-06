package telemetrydb

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/sqlitedb"
)

const (
	// DefaultMaintenanceInterval is how often the writer checkpoints the WAL
	// and enforces the size cap.
	DefaultMaintenanceInterval = 60 * time.Second

	// evictStartPct and evictStopPct are the eviction band: start deleting at
	// 90% of the cap and stop at 85%, so eviction runs in occasional bursts
	// instead of on every tick once the file is near its cap.
	evictStartPct = 90
	evictStopPct  = 85

	// evictBatch rows per DELETE keeps each statement short on the single
	// write connection that ingest shares. At 5000 rows a batch took about 4 s
	// in production (25000 rows in a 20 s pass), and 14 of 879 security items
	// waited over 1 s behind it (#299). 1000 rows cap that wait near 1 s.
	evictBatch = 1000
	// evictPause yields the write connection between batches.
	evictPause = 50 * time.Millisecond
	// vacuumStep pages per incremental_vacuum call, paced like the deletes.
	vacuumStep = 2048
	// passBudget bounds one maintenance pass so a huge eviction spreads over
	// several ticks rather than holding the write connection for minutes.
	passBudget = 20 * time.Second
	// checkpointRetry mirrors the main database's retry interval.
	checkpointRetry = 5 * time.Second
)

// RunMaintenance blocks until ctx is canceled. Each tick it TRUNCATE-
// checkpoints the WAL (it is this file's sole checkpointer, as
// storage.RunPeriodicCheckpoint is the main file's) and enforces the size cap.
func (d *DB) RunMaintenance(ctx context.Context, interval time.Duration, log *slog.Logger) {
	if d.write == nil {
		return
	}
	if interval <= 0 {
		interval = DefaultMaintenanceInterval
	}
	log = log.With("component", "telemetrydb", "db", d.spec.Name)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.maintain(ctx, log)
		}
	}
}

func (d *DB) maintain(ctx context.Context, log *slog.Logger) {
	passCtx, cancel := context.WithTimeout(ctx, passBudget)
	defer cancel()
	sqlitedb.CheckpointDB(passCtx, d.write, checkpointRetry, log)
	pass, err := d.enforceCap(passCtx)
	if ctx.Err() == nil {
		d.logPass(pass, err, log)
	}
}

// capPass is what one enforcement of the size cap did.
type capPass struct {
	evicted int64 // rows deleted
	used    int64 // bytes in use at the last measurement
}

// logPass records what a pass did. The pass budget ends a large eviction on
// purpose and the next tick carries on, so running into it is a warning only
// when the pass deleted nothing or the file is at its cap.
func (d *DB) logPass(pass capPass, err error, log *slog.Logger) {
	overBudget := errors.Is(err, context.DeadlineExceeded)
	attrs := []any{"rows_evicted", pass.evicted, "used_bytes", pass.used, "max_bytes", d.maxBytes}
	switch {
	case err != nil && (!overBudget || pass.evicted == 0 || d.Full()):
		log.Warn("telemetry size cap enforcement failed", append(attrs, "error", err)...)
	case pass.evicted > 0:
		log.Info("telemetry size cap evicted rows", append(attrs, "budget_reached", overBudget)...)
	}
}

// FinalCheckpoint folds the WAL into the file on clean shutdown.
func (d *DB) FinalCheckpoint(log *slog.Logger) {
	if d.write == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sqlitedb.CheckpointDB(ctx, d.write, 0, log)
}

// UsedBytes is the space the file's live pages and its WAL take up. Free
// pages are excluded: they are reusable without growing the file, and
// incremental vacuum returns them to the filesystem.
func (d *DB) UsedBytes(ctx context.Context) (int64, error) {
	var pages, free, size int64
	db := d.write
	if db == nil {
		db = d.read
	}
	if err := db.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages); err != nil {
		return 0, err
	}
	if err := db.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil {
		return 0, err
	}
	if err := db.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&size); err != nil {
		return 0, err
	}
	used := (pages - free) * size
	if st, err := os.Stat(d.path + "-wal"); err == nil {
		used += st.Size()
	}
	return used, nil
}

// EnforceCap evicts the oldest rows of the bulk table while the file is over
// the eviction band, returns freed pages to the filesystem, and updates Full.
func (d *DB) EnforceCap(ctx context.Context) error {
	_, err := d.enforceCap(ctx)
	return err
}

func (d *DB) enforceCap(ctx context.Context) (capPass, error) {
	var pass capPass
	if d.maxBytes <= 0 || d.write == nil {
		return pass, nil
	}
	used, err := d.UsedBytes(ctx)
	if err != nil {
		return pass, err
	}
	pass.used = used
	d.full.Store(used >= d.maxBytes)
	if used < d.maxBytes*evictStartPct/100 {
		return pass, nil
	}
	for used > d.maxBytes*evictStopPct/100 {
		n, err := d.evictOldest(ctx)
		if err != nil {
			return pass, err
		}
		pass.evicted += n
		// Deletes land in the WAL first. Without a checkpoint here the WAL
		// grows by every batch, used never drops, and the loop would empty
		// the table chasing a number that deletes cannot lower.
		d.checkpoint(ctx)
		if used, err = d.UsedBytes(ctx); err != nil {
			return pass, err
		}
		pass.used = used
		d.full.Store(used >= d.maxBytes)
		if n == 0 || !pause(ctx) {
			break
		}
	}
	err = d.vacuum(ctx)
	d.checkpoint(ctx)
	return pass, err
}

// checkpoint is a single TRUNCATE attempt; a reader holding a snapshot only
// delays it to the next attempt.
func (d *DB) checkpoint(ctx context.Context) {
	sqlitedb.CheckpointDB(ctx, d.write, 0, slog.New(slog.DiscardHandler))
}

// evictOldest deletes up to evictBatch rows with the lowest evictCol. Both
// subqueries walk an index on evictCol (the primary key for security_logs,
// idx_samples_1m_ts for samples_1m), so the statement never scans the table.
func (d *DB) evictOldest(ctx context.Context) (int64, error) {
	t, c := d.spec.evictTable, d.spec.evictCol
	q := fmt.Sprintf(`DELETE FROM %[1]s WHERE %[2]s <= COALESCE(
		(SELECT %[2]s FROM %[1]s ORDER BY %[2]s LIMIT 1 OFFSET %[3]d),
		(SELECT MAX(%[2]s) FROM %[1]s))`, t, c, evictBatch-1)
	res, err := d.write.ExecContext(ctx, q)
	if err != nil {
		return 0, fmt.Errorf("evict %s: %w", t, err)
	}
	return res.RowsAffected()
}

// vacuum returns free pages to the filesystem in small steps.
func (d *DB) vacuum(ctx context.Context) error {
	for {
		var free int64
		if err := d.write.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&free); err != nil {
			return err
		}
		if free == 0 {
			return nil
		}
		if _, err := d.write.ExecContext(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, vacuumStep)); err != nil {
			return fmt.Errorf("incremental vacuum: %w", err)
		}
		if !pause(ctx) {
			return nil
		}
	}
}

func pause(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(evictPause):
		return true
	}
}
