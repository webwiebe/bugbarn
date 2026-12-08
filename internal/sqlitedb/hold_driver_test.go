package sqlitedb

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHoldLabel(t *testing.T) {
	cases := map[string]string{
		"":                                                 "",
		"SELECT id FROM monitors WHERE slug=?":             "select monitors",
		"UPDATE monitors SET state = ?":                    "update monitors",
		"UPDATE OR IGNORE events SET a = 1":                "update events",
		"INSERT INTO events (a) VALUES (?)":                "insert events",
		"INSERT OR IGNORE INTO issue_facets(a) VALUES (?)": "insert issue_facets",
		"insert into \"main\".logs (a) values (?)":         "insert logs",
		"DELETE FROM events WHERE id < ?":                  "delete events",
		"WITH x AS (SELECT 1) SELECT * FROM issues":        "with issues",
		"PRAGMA main.wal_checkpoint(PASSIVE)":              "pragma",
		"SELECT 1":                                         "select",
		"UPDATE":                                           "update",
	}
	for q, want := range cases {
		if got := holdLabel(q); got != want {
			t.Errorf("holdLabel(%q) = %q, want %q", q, got, want)
		}
	}
}

// TestWriteDriverRecordsEachBorrow checks that one borrow of the single
// connection gives one record, labeled by its first statement and as long as
// the borrower kept the connection.
func TestWriteDriverRecordsEachBorrow(t *testing.T) {
	var mu sync.Mutex
	got := map[string][]time.Duration{}
	prev := recordHold
	recordHold = func(label string, d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		got[label] = append(got[label], d)
	}
	t.Cleanup(func() { recordHold = prev })

	db, err := sql.Open(WriteDriverName(), "file:"+filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	ctx := context.Background()

	if _, err := db.ExecContext(ctx, `CREATE TABLE t (a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO t (a) VALUES (?)`, 1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	st, err := db.PrepareContext(ctx, `UPDATE t SET a = ?`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ExecContext(ctx, 2); err != nil {
		t.Fatal(err)
	}
	rows, err := st.QueryContext(ctx, 3)
	if err == nil {
		_ = rows.Close()
	}
	_ = st.Close()
	if err := db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	rb, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rb.ExecContext(ctx, `DELETE FROM t`); err != nil {
		t.Fatal(err)
	}
	if err := rb.Rollback(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM t`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("count = %d, err = %v", n, err)
	}

	// A borrow is recorded when the next one takes the connection over, so the
	// last query's own record has not arrived yet.
	mu.Lock()
	defer mu.Unlock()
	if len(got["create"]) != 1 || len(got["insert t"]) != 1 || len(got["update t"]) != 1 || len(got["select t"]) != 0 {
		t.Fatalf("records by label = %v", got)
	}
	if d := got["insert t"][0]; d < 40*time.Millisecond {
		t.Errorf("hold of the transaction = %v, want at least 40ms", d)
	}
}

// Reading a result set keeps the connection taken, so the time between the query
// and the close of its rows counts as hold.
func TestWriteDriverCountsRowIteration(t *testing.T) {
	var mu sync.Mutex
	got := map[string][]time.Duration{}
	prev := recordHold
	recordHold = func(label string, d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		got[label] = append(got[label], d)
	}
	t.Cleanup(func() { recordHold = prev })

	db, err := sql.Open(WriteDriverName(), "file:"+filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `CREATE TABLE t (a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO t (a) VALUES (1), (2)`); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT a FROM t`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		time.Sleep(30 * time.Millisecond)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM t`); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got["select t"]) != 1 {
		t.Fatalf("records by label = %v", got)
	}
	if d := got["select t"][0]; d < 50*time.Millisecond {
		t.Errorf("hold of the read = %v, want at least 50ms", d)
	}
}

// A borrow past the threshold is reported with the text of its first statement.
func TestWriteDriverReportsSlowHold(t *testing.T) {
	var mu sync.Mutex
	var reports [][]string
	prevR, prevT := reportSlowHold, slowHoldThreshold
	reportSlowHold = func(_ string, got []string, _ time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		reports = append(reports, append([]string(nil), got...))
	}
	slowHoldThreshold = 20 * time.Millisecond
	t.Cleanup(func() { reportSlowHold, slowHoldThreshold = prevR, prevT })

	db, err := sql.Open(WriteDriverName(), "file:"+filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "CREATE TABLE   t\n(a INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO t (a) VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DROP TABLE t`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `SELECT 1`); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	// The transaction is the first borrow and sleeps past the threshold. The later
	// ones are reported too when a loaded host makes them that slow.
	want := []string{"CREATE TABLE t (a INTEGER)", "INSERT INTO t (a) VALUES (1)"}
	if len(reports) == 0 || !slices.Equal(reports[0], want) {
		t.Fatalf("slow holds reported = %q", reports)
	}
}

func TestStatementTextTruncates(t *testing.T) {
	if got := statementText(strings.Repeat("a ", 300)); len(got) != 240 {
		t.Fatalf("len = %d", len(got))
	}
}
