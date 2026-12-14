package storage

import (
	"database/sql"
	"log/slog"
	"sync"

	"github.com/XSAM/otelsql"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
)

// dbStatsRegistry tracks the otelsql connection-pool metric registrations keyed
// by the *sql.DB they observe, so Close can unregister the callback and stop
// the gauges from reporting stats for a closed pool.
type dbStatsRegistry struct {
	mu   sync.Mutex
	regs map[*sql.DB]metric.Registration
}

// poolStats is the registry every Store in the process registers its pools in.
// Stores come and go (tests open many); the registry only holds the pools that
// are open.
var poolStats = &dbStatsRegistry{regs: map[*sql.DB]metric.Registration{}}

// register wires otelsql's observable connection-pool gauges (open/idle/in-use
// connections, wait counts, etc.) for db, tagged with a "pool" attribute so the
// read-only and read-write pools are distinguishable in exported metrics.
// Failures are logged, not fatal: metrics are best effort and must never block
// opening the database.
func (r *dbStatsRegistry) register(db *sql.DB, pool string) {
	reg, err := otelsql.RegisterDBStatsMetrics(db,
		otelsql.WithAttributes(semconv.DBSystemSqlite, attribute.String("pool", pool)),
		otelsql.WithMeterProvider(otel.GetMeterProvider()),
	)
	if err != nil {
		slog.Warn("otelsql db stats metrics registration failed", "pool", pool, "err", err)
		return
	}
	r.mu.Lock()
	r.regs[db] = reg
	r.mu.Unlock()
}

// unregister stops the connection-pool gauges registered for db, if any were
// registered.
func (r *dbStatsRegistry) unregister(db *sql.DB) {
	r.mu.Lock()
	reg, ok := r.regs[db]
	if ok {
		delete(r.regs, db)
	}
	r.mu.Unlock()
	if ok {
		_ = reg.Unregister()
	}
}
