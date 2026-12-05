package telemetrydb

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/logtest"
)

// A pass counts the rows it deleted.
func TestEnforceCapCountsEvictedRows(t *testing.T) {
	d := openTest(t, Security, 4<<20)
	fillSecurity(t, d, 12000)
	pass, err := d.enforceCap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var left int64
	if err := d.Read().QueryRow(`SELECT COUNT(*) FROM security_logs`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if pass.evicted != 12000-left || pass.used <= 0 {
		t.Fatalf("pass = %+v with %d rows left", pass, left)
	}
}

// Running out of the pass budget warns only when the eviction got nowhere or
// inserts are refused.
func TestLogPassWarnsOnlyWhenSomethingIsWrong(t *testing.T) {
	budget := fmt.Errorf("evict security_logs: %w", context.DeadlineExceeded)
	cases := []struct {
		name    string
		evicted int64
		full    bool
		err     error
		warns   int
	}{
		{"budget reached after deleting", 5000, false, budget, 0},
		{"budget reached, nothing deleted", 0, false, budget, 1},
		{"budget reached at the cap", 5000, true, budget, 1},
		{"other error", 5000, false, errors.New("disk I/O error"), 1},
		{"finished", 5000, false, nil, 0},
		{"nothing to do", 0, false, nil, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := &DB{maxBytes: 1}
			d.full.Store(c.full)
			log, rec := logtest.New()
			d.logPass(capPass{evicted: c.evicted}, c.err, log)
			if got := len(rec.Warnings()); got != c.warns {
				t.Errorf("%d warnings, want %d", got, c.warns)
			}
		})
	}
}
