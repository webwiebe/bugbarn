package sqlitedb

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// pinSnapshot opens a reader on dbPath, starts a read transaction that pins a WAL
// snapshot, then moves the WAL past it with writes through db. That is the
// production shape (reader pods holding snapshots) that makes a TRUNCATE
// checkpoint wait in SQLite's busy handler. The transaction is the only thing
// that blocks: nothing here loops or generates load. release ends the snapshot.
func pinSnapshot(t *testing.T, db *sql.DB, dbPath string) (release func()) {
	t.Helper()
	growWAL(t, db)
	reader := openReader(t, dbPath)
	tx, err := reader.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read tx: %v", err)
	}
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM projects`).Scan(&n); err != nil {
		t.Fatalf("reader query: %v", err)
	}
	for i := 0; i < 50; i++ {
		if _, err := db.Exec(
			`INSERT INTO projects (slug, name, status, issue_prefix) VALUES (?, ?, 'active', 'Q')`,
			fmt.Sprintf("post-snap-%d", i), fmt.Sprintf("Post Snapshot %d", i),
		); err != nil {
			t.Fatalf("post-snapshot write %d: %v", i, err)
		}
	}
	return func() {
		_ = tx.Rollback()
		_ = reader.Close()
	}
}

// bugbarn#236: a TRUNCATE attempt that a reader snapshot blocks must hand the
// write connection back after the policy's wait, not after the connection's 10s
// busy_timeout. Production stalled 12 to 28s here and failed forwarded check-ins.
//
// SQLite's busy handler waits up to the connection's busy_timeout, so the stall
// is bounded by the busy_timeout in effect when the checkpoint pragma runs. The
// test reads that value on the attempt's own connection. It used to time the
// attempt against wait + 1s, and on a loaded CI host the timing failed with the
// bound intact (2.2s against 2s, Woodpecker pipeline 894).
func TestCheckpointAttemptStallIsBoundedByPolicyBusyTimeout(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bugbarn.db")
	db := openWriter(t, dbPath)
	release := pinSnapshot(t, db, dbPath)
	defer release()

	wait := DefaultCheckpointPolicy().TruncateBusyTimeout
	inEffect := -1
	beforeCheckpointPragma = func(conn *sql.Conn) {
		if err := conn.QueryRowContext(context.Background(), `PRAGMA busy_timeout`).Scan(&inEffect); err != nil {
			t.Errorf("read busy_timeout on the attempt's connection: %v", err)
		}
	}
	defer func() { beforeCheckpointPragma = nil }()

	busy, _, _, err := checkpointAttempt(context.Background(), db, "TRUNCATE", wait)
	if err != nil {
		t.Fatalf("checkpoint attempt: %v", err)
	}
	if busy != 1 {
		t.Fatalf("busy = %d, want 1: the held snapshot did not block TRUNCATE, so this test proves nothing", busy)
	}
	// The write connection is held for the whole attempt, and the busy handler
	// waits this long before the checkpoint gives up with busy=1.
	if want := int(wait.Milliseconds()); inEffect != want {
		t.Errorf("TRUNCATE ran with busy_timeout %dms, want the policy's %dms", inEffect, want)
	}

	// The shortened wait must not leak into the pooled connection: every other
	// writer relies on the 10s busy_timeout from storage.sqliteDSN.
	var got int
	if err := db.QueryRow(`PRAGMA busy_timeout`).Scan(&got); err != nil {
		t.Fatalf("read busy_timeout: %v", err)
	}
	if got != 10000 {
		t.Errorf("busy_timeout after the attempt = %dms, want 10000", got)
	}
}

// tickRecorder is a slog handler that keeps the checkpoint tick records and runs
// onBlocked when a TRUNCATE attempt reports that a reader blocked it. The test
// waits on those records, the transitions the checkpoint code itself reports,
// where it used to wait on wall-clock deadlines and file sizes.
type tickRecorder struct {
	mu        sync.Mutex
	ticks     []tickRecord
	onBlocked func()
}

type tickRecord struct{ mode, result string }

func (r *tickRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *tickRecorder) WithAttrs([]slog.Attr) slog.Handler       { return r }
func (r *tickRecorder) WithGroup(string) slog.Handler            { return r }

func (r *tickRecorder) Handle(_ context.Context, rec slog.Record) error {
	var tick tickRecord
	rec.Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "mode":
			tick.mode = a.Value.String()
		case "result":
			tick.result = a.Value.String()
		}
		return true
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case strings.HasPrefix(rec.Message, "wal checkpoint blocked by reader") && r.onBlocked != nil:
		r.onBlocked()
	case rec.Message == "wal checkpoint":
		r.ticks = append(r.ticks, tick)
	}
	return nil
}

func (r *tickRecorder) last() tickRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.ticks) == 0 {
		return tickRecord{}
	}
	return r.ticks[len(r.ticks)-1]
}

// The other side of the bound: a short wait only helps if the WAL still shrinks.
// PASSIVE ticks never ask for a reset; the Nth tick does, once the snapshot that
// blocked it is gone. This is the 377MB case from 2026-07-16.
//
// Nothing here waits on a clock. The blocked tick ends when its own "blocked by
// reader" record shows up (the retry wait is cut by canceling the context at
// that point), and every later tick has no snapshot to wait for and runs to
// completion. The ticks are checked by the mode and result they report, because
// the WAL file's size after a PASSIVE tick is SQLite's business, and reading it
// there failed under host load (main pipeline 1651) without a change in the code.
func TestWALTruncatesWithinNTicksAfterSnapshotReleased(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bugbarn.db")
	db := openWriter(t, dbPath)
	release := pinSnapshot(t, db, dbPath)

	policy := CheckpointPolicy{TruncateEvery: 3, TruncateBusyTimeout: 100 * time.Millisecond}
	rec := &tickRecorder{}
	log := slog.New(rec)
	runTick := func(ctx context.Context, tick int) {
		t.Helper()
		checkpointTick(ctx, db, tick, &checkpointState{}, policy, log)
	}

	// Ticks 1 and 2 are PASSIVE, tick 3 is TRUNCATE and the snapshot blocks it.
	for tick := 1; tick <= 2; tick++ {
		runTick(context.Background(), tick)
		if got := rec.last(); got.mode != "PASSIVE" {
			t.Fatalf("tick %d ran %q, want PASSIVE", tick, got.mode)
		}
	}
	blockedCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec.onBlocked = cancel
	runTick(blockedCtx, 3)
	if got := rec.last(); got.mode != "TRUNCATE" || got.result != "blocked" {
		t.Fatalf("tick 3 = %+v, want a TRUNCATE blocked by the held snapshot", got)
	}
	if got := walSize(t, dbPath); got == 0 {
		t.Fatal("WAL was truncated while a reader snapshot was held; the scenario does not block TRUNCATE")
	}

	release()
	rec.onBlocked = nil

	// Ticks 4 and 5 are PASSIVE; tick 6 is the Nth and truncates.
	for tick := 4; tick <= 5; tick++ {
		runTick(context.Background(), tick)
		if got := rec.last(); got.mode != "PASSIVE" {
			t.Fatalf("tick %d ran %q, want PASSIVE: TruncateEvery is not honored", tick, got.mode)
		}
	}
	runTick(context.Background(), 6)
	if got := rec.last(); got.mode != "TRUNCATE" || got.result != "truncated" {
		t.Fatalf("tick 6 = %+v, want a TRUNCATE that truncated", got)
	}
	if got := walSize(t, dbPath); got != 0 {
		t.Errorf("WAL is %d bytes after the Nth tick with no snapshot held, want 0", got)
	}
}

// LegacyCheckpointPolicy must stay what production ran before bugbarn#236, so the
// env knobs can restore it: TRUNCATE on every tick.
func TestLegacyPolicyTruncatesEveryTick(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bugbarn.db")
	db := openWriter(t, dbPath)
	growWAL(t, db)

	checkpointTick(context.Background(), db, 1, &checkpointState{}, LegacyCheckpointPolicy(), quietLogger())
	if got := walSize(t, dbPath); got != 0 {
		t.Errorf("WAL is %d bytes after one legacy tick, want 0", got)
	}
}

// A WAL that stops truncating must file an issue in BugBarn itself: the size
// report logs at Error above WarnBytes (selflog captures Error) and stays below
// Error otherwise.
func TestReportWALSizeLogsErrorAboveThreshold(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	size := int64(100)
	policy := CheckpointPolicy{
		WALSize:   func() (int64, error) { return size, nil },
		WarnBytes: 1000,
	}

	reportWALSize(policy, log)
	if strings.Contains(buf.String(), `"level":"ERROR"`) {
		t.Fatalf("below the threshold must not log at Error: %s", buf.String())
	}
	if !strings.Contains(buf.String(), `"wal_bytes":100`) {
		t.Errorf("size not logged: %s", buf.String())
	}

	buf.Reset()
	size = 1001
	reportWALSize(policy, log)
	if !strings.Contains(buf.String(), `"level":"ERROR"`) || !strings.Contains(buf.String(), `"wal_bytes":1001`) {
		t.Errorf("above the threshold must log at Error with the size: %s", buf.String())
	}

	buf.Reset()
	size = 1000
	reportWALSize(policy, log)
	if strings.Contains(buf.String(), `"level":"ERROR"`) {
		t.Errorf("exactly at the threshold must not log at Error: %s", buf.String())
	}

	buf.Reset()
	reportWALSize(CheckpointPolicy{}, log)
	if buf.Len() != 0 {
		t.Errorf("no size source must log nothing: %s", buf.String())
	}
}

func TestWALFileSizeMissingIsZero(t *testing.T) {
	got, err := WALFileSize(filepath.Join(t.TempDir(), "none.db"))()
	if err != nil || got != 0 {
		t.Errorf("missing WAL = %d, %v; want 0, nil", got, err)
	}
}

func TestCheckpointPolicyDefaults(t *testing.T) {
	got := CheckpointPolicy{}.normalized()
	want := DefaultCheckpointPolicy()
	if got.TruncateEvery != want.TruncateEvery || got.TruncateBusyTimeout != want.TruncateBusyTimeout {
		t.Errorf("zero policy normalizes to %+v, want %+v", got, want)
	}
	if want.TruncateEvery != 10 || want.TruncateBusyTimeout != time.Second {
		t.Errorf("default policy = %+v, want TRUNCATE every 10 ticks with a 1s wait", want)
	}
	legacy := LegacyCheckpointPolicy()
	if legacy.TruncateEvery != 1 || legacy.TruncateBusyTimeout != 10*time.Second {
		t.Errorf("legacy policy = %+v, want TRUNCATE every tick with a 10s wait", legacy)
	}
}
