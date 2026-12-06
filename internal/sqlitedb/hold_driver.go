package sqlitedb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"modernc.org/sqlite"

	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// holdDriverBase is the name the main database's write pool driver is registered
// under: the SQLite driver that times how long each borrower keeps the connection.
const holdDriverBase = "sqlite-write-hold"

var (
	registerHoldOnce sync.Once
	holdDriver       = BaseDriverName

	holdHistogram metric.Float64Histogram
	// slowHoldThreshold is the hold from which a borrow is logged with the text of
	// its first statement, so a long hold can be traced to a query.
	slowHoldThreshold = 250 * time.Millisecond
	// reportSlowHold logs one slow borrow at Warn (selflog sends only ERROR).
	reportSlowHold = func(label string, stmts []string, d time.Duration) {
		slog.Warn("slow write connection hold", "first_stmt", label, "hold_ms", d.Milliseconds(),
			"statements", len(stmts), "first", stmts[0], "last", stmts[len(stmts)-1])
	}
	// recordHold reports one borrow of the write connection. Tests replace it.
	recordHold = func(label string, d time.Duration) {
		if holdHistogram != nil {
			holdHistogram.Record(context.Background(), float64(d)/float64(time.Millisecond),
				metric.WithAttributes(attribute.String("first_stmt", label)))
		}
	}
)

// WriteDriverName registers (once) the driver for the main database's single
// write connection. It is DriverName plus a histogram, bugbarn.db.write.hold, of
// how long each borrower kept the connection, labeled by the verb and table of
// its first statement. The pool waits (db.sql.connection.wait) say writes queue;
// this says who they queue behind (#300).
func WriteDriverName() string {
	registerHoldOnce.Do(func() {
		holdHistogram, _ = tracing.Meter().Float64Histogram(
			"bugbarn.db.write.hold",
			metric.WithDescription("Time a borrower keeps the single write connection, by its first statement."),
			metric.WithUnit("ms"),
			metric.WithExplicitBucketBoundaries(0.5, 1, 2, 5, 10, 20, 50, 100, 250, 500, 1000, 2500, 5000, 10000),
		)
		sql.Register(holdDriverBase, holdTimedDriver{base: &sqlite.Driver{}})
		holdDriver = registerTracedOn(holdDriverBase, nil)
	})
	return holdDriver
}

type holdTimedDriver struct{ base driver.Driver }

func (d holdTimedDriver) Open(dsn string) (driver.Conn, error) {
	c, err := d.base.Open(dsn)
	if err != nil {
		return nil, err
	}
	return &holdTimedConn{Conn: c}, nil
}

// holdTimedConn forwards every interface database/sql uses on the SQLite
// connection. database/sql gives the connection to one borrower at a time. A
// borrow starts at its first statement (or at the session reset a pooled
// connection gets when it is handed on) and ends at the last statement or the
// commit or rollback of its transaction. It is recorded when the next borrower
// takes the connection over: otelsql hides IsValid, so the return to the pool is
// not visible here.
type holdTimedConn struct {
	driver.Conn

	mu    sync.Mutex
	since time.Time
	last  time.Time
	label string
	stmts []string
}

// touch starts the borrow if none is open and labels it with the first statement.
func (c *holdTimedConn) touch(query string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.since.IsZero() {
		c.since = time.Now()
	}
	if c.label == "" {
		c.label = holdLabel(query)
	}
	if query != "" && len(c.stmts) < maxHoldStatements {
		c.stmts = append(c.stmts, statementText(query))
	}
}

// maxHoldStatements bounds the statements one borrow remembers for the slow-hold log.
const maxHoldStatements = 64

// statementText is the first statement of a borrow for the slow-hold log: one
// line, at most 240 bytes. Statements carry placeholders, not values.
func statementText(query string) string {
	q := strings.Join(strings.Fields(query), " ")
	if len(q) > 240 {
		q = q[:240]
	}
	return q
}

// done marks the end of the latest piece of work of the borrow.
func (c *holdTimedConn) done() {
	c.mu.Lock()
	c.last = time.Now()
	c.mu.Unlock()
}

func (c *holdTimedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	c.touch(query)
	defer c.done()
	return c.timedRows(q.QueryContext(ctx, query, args))
}

func (c *holdTimedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	e, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	c.touch(query)
	defer c.done()
	return e.ExecContext(ctx, query, args)
}

func (c *holdTimedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.touch(query)
	defer c.done()
	var st driver.Stmt
	var err error
	if p, ok := c.Conn.(driver.ConnPrepareContext); ok {
		st, err = p.PrepareContext(ctx, query)
	} else {
		st, err = c.Prepare(query)
	}
	if err != nil {
		return nil, err
	}
	return &holdTimedStmt{Stmt: st, conn: c}, nil
}

// holdTimedStmt ends a borrow's work at the end of a prepared statement's run.
type holdTimedStmt struct {
	driver.Stmt
	conn *holdTimedConn
}

func (s *holdTimedStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	e, ok := s.Stmt.(driver.StmtExecContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	defer s.conn.done()
	return e.ExecContext(ctx, args)
}

func (s *holdTimedStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	q, ok := s.Stmt.(driver.StmtQueryContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	defer s.conn.done()
	return s.conn.timedRows(q.QueryContext(ctx, args))
}

// timedRows wraps a result set so reading it counts as work of the borrow: the
// connection stays taken until the caller closes the rows.
func (c *holdTimedConn) timedRows(r driver.Rows, err error) (driver.Rows, error) {
	if err != nil || r == nil {
		return r, err
	}
	return &holdTimedRows{Rows: r, conn: c}, nil
}

// holdTimedRows stamps the borrow's last activity on every step and on close.
type holdTimedRows struct {
	driver.Rows
	conn *holdTimedConn
}

func (r *holdTimedRows) Next(dest []driver.Value) error {
	defer r.conn.done()
	return r.Rows.Next(dest)
}

func (r *holdTimedRows) Close() error {
	defer r.conn.done()
	return r.Rows.Close()
}

func (c *holdTimedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.touch("")
	defer c.done()
	var tx driver.Tx
	var err error
	if b, ok := c.Conn.(driver.ConnBeginTx); ok {
		tx, err = b.BeginTx(ctx, opts)
	} else {
		tx, err = c.Conn.Begin() //nolint:staticcheck // fallback for drivers without BeginTx
	}
	if err != nil {
		return nil, err
	}
	return &holdTimedTx{Tx: tx, conn: c}, nil
}

// holdTimedTx ends a borrow's work at commit or rollback.
type holdTimedTx struct {
	driver.Tx
	conn *holdTimedConn
}

func (t *holdTimedTx) Commit() error {
	defer t.conn.done()
	return t.Tx.Commit()
}

func (t *holdTimedTx) Rollback() error {
	defer t.conn.done()
	return t.Tx.Rollback()
}

func (c *holdTimedConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

// ResetSession runs when database/sql hands a pooled connection to a new
// borrower: the previous borrow is over and is recorded, the new one starts.
func (c *holdTimedConn) ResetSession(ctx context.Context) error {
	c.mu.Lock()
	since, last, label, stmts := c.since, c.last, c.label, c.stmts
	c.since, c.last, c.label, c.stmts = time.Now(), time.Time{}, "", nil
	c.mu.Unlock()
	if !since.IsZero() && last.After(since) {
		if label == "" {
			label = "none"
		}
		recordHold(label, last.Sub(since))
		if d := last.Sub(since); d >= slowHoldThreshold && len(stmts) > 0 {
			reportSlowHold(label, stmts, d)
		}
	}
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

// holdLabel names a statement by its verb and table ("insert events", "update
// monitors"), so the histogram has one series per kind of write and not per
// statement text. An empty or unknown statement is labeled by its verb.
func holdLabel(query string) string {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return ""
	}
	verb := words[0]
	var after string
	switch verb {
	case "insert", "replace":
		after = "into"
	case "update":
		return verb + tableAfter(words, 0)
	case "delete", "select", "with":
		after = "from"
	default:
		return verb
	}
	for i, w := range words {
		if w == after {
			return verb + tableAfter(words, i)
		}
	}
	return verb
}

// tableAfter returns " <table>" for the word after words[i], without quotes,
// schema prefix or column list, or "" when there is none. It skips the
// "or <conflict clause>" of an "update or ...".
func tableAfter(words []string, i int) string {
	i++
	if i+1 < len(words) && words[i] == "or" {
		i += 2
	}
	if i >= len(words) {
		return ""
	}
	t := strings.Trim(words[i], "\"`[](),;")
	if p := strings.IndexByte(t, '('); p >= 0 {
		t = t[:p]
	}
	if p := strings.LastIndexByte(t, '.'); p >= 0 {
		t = t[p+1:]
	}
	if t == "" {
		return ""
	}
	return " " + t
}
