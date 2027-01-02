package storage

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/wiebe-xyz/bugbarn/internal/sqlitedb"
)

const (
	defaultDBPath  = ".data/bugbarn.db"
	defaultProject = "default"
	issueIDPrefix  = "issue-"
	eventIDPrefix  = "event-"
	// timeLayout writes every stored timestamp with a nine-digit fraction.
	// SQLite compares these columns as text, and RFC3339Nano trims trailing
	// zeros, so inside one second "…:55.12Z" sorted after "…:55.123Z" (#253).
	// A fixed width makes text order equal time order.
	timeLayout = "2006-01-02T15:04:05.000000000Z07:00"
	// parseLayout reads both the fixed-width form and the trimmed form that
	// rows written before #253 still carry.
	parseLayout = time.RFC3339Nano
)

var (
	uuidPattern     = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\b`)
	ipv4Pattern     = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	longNumber      = regexp.MustCompile(`\b\d{4,}\b`)
	hexAddress      = regexp.MustCompile(`(?i)\b0x[0-9a-f]{6,}\b`)
	whitespace      = regexp.MustCompile(`\s+`)
	pathNumber      = regexp.MustCompile(`/\d+`)
	trimPunctuation = regexp.MustCompile(`^[\s:;,_\-]+|[\s:;,_\-]+$`)
)

// OpenReadOnly opens a read-only connection to an existing SQLite database.
// The returned Store has no write connection (db is nil) and skips schema
// initialisation and migrations — the database must already be set up.
// All read methods that go through readDB() work as normal; write methods
// will fail because db is nil.
func OpenReadOnly(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		path = defaultDBPath
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, wrapErr(err, "OpenReadOnly")
	}
	return openReadOnlyDSN(sqliteReadOnlyDSN(absPath))
}

// openReadOnlyDSN is OpenReadOnly on a full DSN. Tests add readonly_shm=1, the
// state a reader pod is in because its volume is mounted read-only.
func openReadOnlyDSN(dsn string) (*Store, error) {
	roDB, err := sql.Open(sqlitedb.ReadOnlyDriverName(), dsn)
	if err != nil {
		return nil, wrapErr(err, "openReadOnlyDSN")
	}
	roDB.SetMaxOpenConns(4)
	// Keep every connection: database/sql keeps 2 idle by default and closes the
	// rest, so a page that fires 3 or 4 requests at once reopened a connection with
	// a cold page cache each time.
	roDB.SetMaxIdleConns(4)
	poolStats.register(roDB, "read")

	// Verify the database is reachable.
	if err := roDB.Ping(); err != nil {
		poolStats.unregister(roDB)
		_ = roDB.Close()
		return nil, wrapErr(err, "openReadOnlyDSN")
	}

	return newStore(&core{db: nil, roDB: roDB}), nil
}

func Open(path string) (*Store, error) {
	return open(path, true)
}

// open is Open with control over the one-time background fingerprint migration.
// Tests that set explicit fingerprints pass autoMigrate=false: the migration
// recomputes fingerprints from event material, which would otherwise race the
// test and clobber the explicit values it just wrote.
func open(path string, autoMigrate bool) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		path = defaultDBPath
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, wrapErr(err, "open")
	}

	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, wrapErr(err, "open")
	}

	db, err := sql.Open(sqlitedb.WriteDriverName(), sqliteDSN(absPath))
	if err != nil {
		return nil, wrapErr(err, "open")
	}
	db.SetMaxOpenConns(1)
	poolStats.register(db, "write")

	roDB, err := sql.Open(sqlitedb.DriverName(), sqliteReadOnlyDSN(absPath))
	if err != nil {
		poolStats.unregister(db)
		_ = db.Close()
		return nil, wrapErr(err, "open")
	}
	roDB.SetMaxOpenConns(4)
	// Keep every connection: database/sql keeps 2 idle by default and closes the
	// rest, so a page that fires 3 or 4 requests at once reopened a connection with
	// a cold page cache each time.
	roDB.SetMaxIdleConns(4)
	poolStats.register(roDB, "read")

	c := &core{
		db: db, roDB: roDB,
		mergeFingerprintCollisions: os.Getenv("BUGBARN_FINGERPRINT_MERGE") == "true",
	}
	ctx := context.Background()
	if err := c.init(ctx); err != nil {
		poolStats.unregister(roDB)
		poolStats.unregister(db)
		_ = roDB.Close()
		_ = db.Close()
		return nil, wrapErr(err, "open")
	}
	if autoMigrate {
		c.startFingerprintMigration()
	}
	return newStore(c), nil
}

// startFingerprintMigration runs the one-time fingerprint migration for the
// lifetime of the store: Close cancels it and waits for it to return.
func (s *core) startFingerprintMigration() {
	ctx, cancel := context.WithCancel(context.Background())
	s.bgCancel = cancel
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		err := s.migrateFingerprints(ctx)
		switch {
		case err == nil:
		case ctx.Err() != nil:
			slog.Warn("fingerprint migration stopped before it finished", "err", err)
		default:
			slog.Error("fingerprint migration failed", "err", err)
		}
		switch err := s.backfillIssueSeverity(ctx); {
		case err == nil:
		case ctx.Err() != nil:
		default:
			slog.Error("issue severity backfill failed", "err", err)
		}
		switch err := s.buildIndexes(ctx, deferredIndexes); {
		case err == nil:
		case ctx.Err() != nil:
		default:
			slog.Error("deferred index build failed", "err", err)
		}
	}()
}

func (s *core) Close() error {
	if s == nil {
		return nil
	}
	if s.bgCancel != nil {
		s.bgCancel()
	}
	s.bg.Wait()
	var firstErr error
	if s.roDB != nil {
		poolStats.unregister(s.roDB)
		if err := s.roDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.db != nil {
		poolStats.unregister(s.db)
		if err := s.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *core) readDB() *sql.DB {
	if s.roDB != nil {
		return s.roDB
	}
	return s.db
}

// DefaultProjectID returns the numeric ID of the default project.
func (s *core) DefaultProjectID() int64 {
	return s.defaultProjectID
}

// DB returns the underlying *sql.DB. Use sparingly — prefer Store methods.
func (s *core) DB() *sql.DB {
	return s.db
}
