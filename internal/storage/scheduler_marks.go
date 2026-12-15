package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// SchedulerMark returns when the named schedule last ran, or the zero time when
// it never did.
func (s *SettingsStore) SchedulerMark(ctx context.Context, name string) (time.Time, error) {
	var at string
	err := s.readDB().QueryRowContext(ctx, `SELECT at FROM scheduler_marks WHERE name = ?`, name).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, wrapErr(err, "read scheduler mark")
	}
	return parseTime(at)
}

// SetSchedulerMark records that the named schedule ran at at.
func (s *SettingsStore) SetSchedulerMark(ctx context.Context, name string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO scheduler_marks (name, at) VALUES (?, ?)
ON CONFLICT(name) DO UPDATE SET at = excluded.at`, name, formatTime(at))
	return wrapErr(err, "write scheduler mark")
}
