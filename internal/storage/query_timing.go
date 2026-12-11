package storage

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// timedRows is a query on one pooled connection with its time split in three:
// waiting for the connection, handing the statement to the driver, and the
// first rows.Next, where SQLite runs the statement. The driver's own span ends
// before that step, so a slow scan shows up in no child span. Close returns the
// connection to the pool.
type timedRows struct {
	*sql.Rows
	conn     *sql.Conn
	acquire  time.Duration
	prepare  time.Duration
	firstRow time.Duration
	started  bool
}

// queryTimed runs query on the read pool like QueryContext does.
func (s *core) queryTimed(ctx context.Context, query string, args ...any) (*timedRows, error) {
	began := time.Now()
	conn, err := s.readDB().Conn(ctx)
	if err != nil {
		return nil, err
	}
	acquired := time.Now()
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &timedRows{Rows: rows, conn: conn, acquire: acquired.Sub(began), prepare: time.Since(acquired)}, nil
}

// Next is rows.Next, timing the first call.
func (t *timedRows) Next() bool {
	if t.started {
		return t.Rows.Next()
	}
	t.started = true
	began := time.Now()
	ok := t.Rows.Next()
	t.firstRow = time.Since(began)
	return ok
}

// Close closes the rows and gives the connection back. Like sql.Rows.Close its
// error says nothing a caller can act on after the scan, so it returns none.
func (t *timedRows) Close() {
	_ = t.Rows.Close()
	_ = t.conn.Close()
}

// annotate puts the timings and the pool's state on span. wait_ms and
// wait_count are totals since the process started, so the difference between two
// requests is what the second one queued behind.
func (t *timedRows) annotate(span trace.Span, db *sql.DB) {
	stats := db.Stats()
	span.SetAttributes(
		attribute.Int64("db.acquire_ms", t.acquire.Milliseconds()),
		attribute.Int64("db.prepare_ms", t.prepare.Milliseconds()),
		attribute.Int64("db.first_row_ms", t.firstRow.Milliseconds()),
		attribute.Int("db.pool_open", stats.OpenConnections),
		attribute.Int("db.pool_idle", stats.Idle),
		attribute.Int64("db.pool_wait_count", stats.WaitCount),
		attribute.Int64("db.pool_wait_ms", stats.WaitDuration.Milliseconds()),
		attribute.Int64("db.pool_idle_closed", stats.MaxIdleClosed),
	)
}

// planOnce remembers the query plan per statement, so a span can say which index
// the statement used without running EXPLAIN on every request.
var (
	planOnce  sync.Map // query -> string
	planCount atomic.Int32
)

// planCacheMax bounds the plan cache; the distinct list statements number in the dozens.
const planCacheMax = 128

// queryPlanText returns the EXPLAIN QUERY PLAN of query, computed once per
// process. An empty string means the plan could not be read.
func (s *core) queryPlanText(ctx context.Context, query string, args ...any) string {
	if v, ok := planOnce.Load(query); ok {
		return v.(string)
	}
	rows, err := s.readDB().QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var plan string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if rows.Scan(&id, &parent, &unused, &detail) != nil {
			return ""
		}
		if plan != "" {
			plan += "; "
		}
		plan += detail
	}
	if planCount.Add(1) <= planCacheMax {
		planOnce.Store(query, plan)
	}
	return plan
}
