package storage

import "context"

// deferredIndexes are indexes on large tables. A migration that builds one
// keeps the writer from listening for as long as the build takes (#319), so
// they are built here, after start-up, in order. Each entry is one
// `CREATE INDEX IF NOT EXISTS` statement.
//
// A build holds the write connection until it is done: queued writes wait, and
// nothing is lost. SQLite cannot split one build. A query must work without the
// index, as readers can run before it exists.
var deferredIndexes []string

// buildIndexes runs the statements one at a time, outside any transaction, so
// that queued writes get the connection between two builds.
func (s *core) buildIndexes(ctx context.Context, statements []string) error {
	for _, statement := range statements {
		if _, err := s.db.ExecContext(ctx, statement); err != nil {
			return wrapErr(err, "build deferred index")
		}
	}
	return nil
}
