package storage

import (
	"context"
	"strings"
)

// SetAPIKeyHint stores the short hint shown next to a key in the listing.
func (s *APIKeyStore) SetAPIKeyHint(ctx context.Context, id int64, hint string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO api_key_hints (key_id, hint) VALUES (?, ?) ON CONFLICT(key_id) DO UPDATE SET hint = excluded.hint`, id, hint)
	return wrapErr(err, "set api key hint")
}

// APIKeyHints returns the hint of every key that has one, by key id. A database
// the writer has not migrated yet has none.
func (s *APIKeyStore) APIKeyHints(ctx context.Context) (map[int64]string, error) {
	out := map[int64]string{}
	rows, err := s.readDB().QueryContext(ctx, `SELECT key_id, hint FROM api_key_hints`)
	if err != nil {
		if strings.Contains(err.Error(), "no such table: api_key_hints") {
			return out, nil
		}
		return nil, wrapErr(err, "query api key hints")
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var hint string
		if err := rows.Scan(&id, &hint); err != nil {
			return nil, wrapErr(err, "scan api key hint")
		}
		out[id] = hint
	}
	return out, wrapErr(rows.Err(), "api key hint rows")
}
