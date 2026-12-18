package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/sqlitedb"
)

func TestAPIKeyHintsFollowTheKey(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	ctx := context.Background()
	home, err := store.ProjectBySlug(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateAPIKey(ctx, "web", home.ID, "hash-1", "ingest")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKeyHint(ctx, key.ID, "ab12…wxyz"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKeyHint(ctx, key.ID, "cd34…qrst"); err != nil {
		t.Fatal(err)
	}
	hints, err := store.APIKeyHints(ctx)
	if err != nil || hints[key.ID] != "cd34…qrst" {
		t.Fatalf("hints = %v, %v", hints, err)
	}
	if err := store.DeleteAPIKey(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	if hints, _ = store.APIKeyHints(ctx); len(hints) != 0 {
		t.Errorf("hint outlived its key: %v", hints)
	}
}

// A database the writer has not migrated yet has no hint table: the listing
// still works. A table that cannot be read is an error.
func TestAPIKeyHintsToleratePartialSchemas(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "bugbarn.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	side, err := sql.Open(sqlitedb.DriverName(), "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer side.Close()
	ctx := context.Background()

	if _, err := side.ExecContext(ctx, `DROP TABLE api_key_hints`); err != nil {
		t.Fatal(err)
	}
	if hints, err := store.APIKeyHints(ctx); err != nil || len(hints) != 0 {
		t.Fatalf("without the table: %v, %v", hints, err)
	}
	if _, err := side.ExecContext(ctx, `CREATE TABLE api_key_hints (key_id INTEGER, hint TEXT); INSERT INTO api_key_hints VALUES (1, NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.APIKeyHints(ctx); err == nil {
		t.Fatal("an unreadable hint row passed silently")
	}
}
