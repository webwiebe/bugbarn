package storage

import (
	"strings"
	"time"
)

func formatTime(value time.Time) string {
	return value.UTC().Format(timeLayout)
}

func parseTime(value string) (time.Time, error) {
	if strings.TrimSpace(value) == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(parseLayout, value)
	if err == nil {
		return t, nil
	}
	// CURRENT_TIMESTAMP column defaults store "2006-01-02 15:04:05" in UTC.
	if t, sqliteErr := time.Parse(sqliteTimestampLayout, value); sqliteErr == nil {
		return t, nil
	}
	return time.Time{}, err
}

// sqliteTimestampLayout is the form SQLite's CURRENT_TIMESTAMP writes. Columns
// that rely on that default (releases.created_at) hold it unless a writer
// stores a time itself.
const sqliteTimestampLayout = "2006-01-02 15:04:05"


func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
