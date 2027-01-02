package storage

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestBuildIndexesIsRepeatableAndReportsAFailure(t *testing.T) {
	t.Parallel()
	store, err := open(filepath.Join(t.TempDir(), "bugbarn.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	list := []string{`CREATE INDEX IF NOT EXISTS idx_deferred_probe ON events(received_at)`}
	for range 2 {
		if err := store.buildIndexes(ctx, list); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'idx_deferred_probe'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("index count = %d, %v", n, err)
	}
	if err := store.buildIndexes(ctx, []string{`CREATE INDEX idx_x ON no_such_table(a)`}); err == nil {
		t.Fatal("no error for a statement that fails")
	}
}

// slowOnLargeTable matches the statements whose time grows with the rows of a
// large table: an index build, a data rewrite and a table copy.
var slowOnLargeTable = regexp.MustCompile(`(?is)(CREATE\s+(UNIQUE\s+)?INDEX\b[^;]*?\bON\s+|\bUPDATE\s+|\bDELETE\s+FROM\s+|\bSELECT\b[^;]*?\bFROM\s+)(events|log_entries|event_facets|issues|analytics_pageviews)\b`)

// A migration runs before the writer listens, so a slow one delays every write
// for its whole length (#319). Migrations up to 00040 predate the rule.
func TestNewMigrationsDoNoSlowWorkOnLargeTables(t *testing.T) {
	t.Parallel()
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		version, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil {
			t.Fatal(err)
		}
		if version <= 40 {
			continue
		}
		raw, err := migrationFiles.ReadFile("migrations/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		if found := slowOnLargeTable.FindString(up); found != "" {
			t.Errorf("%s: %q runs before the writer listens; put an index in deferredIndexes and backfill in batches after start", e.Name(), found)
		}
	}
}

func TestSlowOnLargeTablePattern(t *testing.T) {
	t.Parallel()
	for statement, slow := range map[string]bool{
		"CREATE INDEX IF NOT EXISTS i\n    ON events(received_at);":    true,
		"UPDATE issues SET severity = 'x';":                            true,
		"INSERT INTO t SELECT * FROM log_entries;":                     true,
		"ALTER TABLE events ADD COLUMN x TEXT;":                        false,
		"CREATE INDEX i ON monitors(slug);":                            false,
		"CREATE TRIGGER t AFTER UPDATE OF status ON issues BEGIN END;": false,
	} {
		if got := slowOnLargeTable.MatchString(statement); got != slow {
			t.Errorf("%q: slow = %v, want %v", statement, got, slow)
		}
	}
}
