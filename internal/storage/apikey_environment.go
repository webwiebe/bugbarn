package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// A reader can serve a database the writer has not migrated yet. Until the
// column exists no key is bound, so the key reads fall back to an empty string.
// A key check that failed instead would turn every event away.
func isMissingKeyEnvironment(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such column: environment")
}

const apiKeySelect = `SELECT id, name, project_id, key_sha256, scope, created_at, last_used_at, `

// queryAPIKeys reads whole api_keys rows; tail is the WHERE or ORDER BY clause.
func (s *APIKeyStore) queryAPIKeys(ctx context.Context, tail string, args ...any) ([]domain.APIKey, error) {
	rows, err := s.readDB().QueryContext(ctx, apiKeySelect+`environment FROM api_keys `+tail, args...)
	if isMissingKeyEnvironment(err) {
		rows, err = s.readDB().QueryContext(ctx, apiKeySelect+`'' FROM api_keys `+tail, args...)
	}
	if err != nil {
		return nil, wrapErr(err, "query api keys")
	}
	defer rows.Close()

	var keys []domain.APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, wrapErr(err, "scan api key")
		}
		keys = append(keys, k)
	}
	return keys, wrapErr(rows.Err(), "api key rows")
}

func scanAPIKey(rows *sql.Rows) (domain.APIKey, error) {
	var k domain.APIKey
	var createdAt string
	var lastUsedAt sql.NullString
	if err := rows.Scan(&k.ID, &k.Name, &k.ProjectID, &k.KeySHA256, &k.Scope, &createdAt, &lastUsedAt, &k.Environment); err != nil {
		return domain.APIKey{}, err
	}
	k.CreatedAt, _ = parseTime(createdAt)
	if lastUsedAt.Valid {
		k.LastUsedAt, _ = parseTime(lastUsedAt.String)
	}
	return k, nil
}

// LookupAPIKeySHA256 is ValidAPIKeySHA256 that also returns the key's row id, so
// a request can be traced to the key that authenticated it, and the environment
// the key is bound to (empty for none).
func (s *APIKeyStore) LookupAPIKeySHA256(
	ctx context.Context, keySHA256 string,
) (keyID, projectID int64, scope, environment string, found bool, err error) {
	const head, tail = `SELECT id, project_id, scope, `, ` FROM api_keys WHERE key_sha256 = ?`
	dest := []any{&keyID, &projectID, &scope, &environment}
	err = s.readDB().QueryRowContext(ctx, head+`environment`+tail, keySHA256).Scan(dest...)
	if isMissingKeyEnvironment(err) {
		err = s.readDB().QueryRowContext(ctx, head+`''`+tail, keySHA256).Scan(dest...)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, "", "", false, nil
	}
	if err != nil {
		return 0, 0, "", "", false, wrapErr(err, "look up api key")
	}
	return keyID, projectID, scope, environment, true, nil
}

// SetAPIKeyEnvironment binds the key to env, or releases it when env is "".
func (s *APIKeyStore) SetAPIKeyEnvironment(ctx context.Context, id int64, env string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE api_keys SET environment = ? WHERE id = ?`, env, id)
	if err != nil {
		return wrapErr(err, "set api key environment")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return wrapErr(err, "set api key environment")
	}
	if n == 0 {
		return apperr.NotFound("api key not found", nil)
	}
	return nil
}
