package api

import (
	"database/sql"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/analytics"
	"github.com/wiebe-xyz/bugbarn/internal/sqlitedb"
)

// The zero-fill keys must be the keys the store groups by. SQLite is the
// reference: every day from 2020 to 2030 gets the same key from both.
func TestSQLiteWeekKeyMatchesStrftime(t *testing.T) {
	t.Parallel()

	db, err := sql.Open(sqlitedb.BaseDriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	for day := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC); day.Year() < 2031; day = day.AddDate(0, 0, 1) {
		var want string
		if err := db.QueryRow(`SELECT strftime('%Y-W%W', ?)`, day.Format("2006-01-02")).Scan(&want); err != nil {
			t.Fatal(err)
		}
		if got := sqliteWeekKey(day); got != want {
			t.Fatalf("sqliteWeekKey(%s) = %s, strftime says %s", day.Format("2006-01-02"), got, want)
		}
	}
}

// A stored week keeps its row, and the weeks around it are zero-filled with the
// keys the store would have produced, including both halves of a New Year week.
func TestZeroFillTimelineWeeksUseTheStoreKeys(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	end := time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC)
	got := zeroFillTimeline([]analytics.TimelineBucket{{Date: "2027-W01", Pageviews: 7}}, start, end, "week")
	var keys []string
	for _, b := range got {
		keys = append(keys, b.Date)
	}
	want := []string{"2026-W50", "2026-W51", "2026-W52", "2027-W00", "2027-W01", "2027-W02"}
	if len(keys) != len(want) {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("keys = %v, want %v", keys, want)
		}
	}
	if got[4].Pageviews != 7 {
		t.Fatalf("the stored week lost its views: %+v", got[4])
	}
}
