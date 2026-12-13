package storage

import (
	"context"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestEventsWhere(t *testing.T) {
	t.Parallel()
	where, args := eventsWhere(0, "e.id = ?", 7)
	if where != "\nWHERE e.id = ?" || len(args) != 1 || args[0] != 7 {
		t.Fatalf("no project: %q %v", where, args)
	}
	where, args = eventsWhere(3, "e.id = ?", 7)
	if where != "\nWHERE e.project_id = ? AND e.id = ?" || len(args) != 2 || args[0] != int64(3) || args[1] != 7 {
		t.Fatalf("project: %q %v", where, args)
	}
}

func failureTestEvent() event.ProcessedEvent {
	return processedEventFrom(event.Event{
		ReceivedAt: time.Date(2026, 4, 15, 12, 0, 1, 0, time.UTC),
		ObservedAt: time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC),
		Severity:   "ERROR",
		Message:    "boom",
		Exception:  event.Exception{Type: "panic", Message: "boom"},
	})
}

// A failure at any step of PersistProcessedEvent comes back as an error and
// stores no event for the caller.
func TestPersistProcessedEventReportsFailureAtEachStep(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		breakIt func(t *testing.T, s *Store) context.Context
	}{
		{"upsert", func(t *testing.T, s *Store) context.Context {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx
		}},
		{"insert event", func(t *testing.T, s *Store) context.Context {
			if _, err := s.DB().Exec(`DROP TABLE events`); err != nil {
				t.Fatal(err)
			}
			return context.Background()
		}},
		{"facets", func(t *testing.T, s *Store) context.Context {
			if _, err := s.DB().Exec(`DROP TABLE issue_facets`); err != nil {
				t.Fatal(err)
			}
			return context.Background()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := openTestStore(t)
			ctx := tc.breakIt(t, store)
			issue, evt, isNew, regressed, err := store.PersistProcessedEvent(ctx, failureTestEvent())
			if err == nil {
				t.Fatal("want an error")
			}
			if issue.ID != "" || evt.ID != "" || isNew || regressed {
				t.Fatalf("a failed persist returned data: %+v %+v %v %v", issue, evt, isNew, regressed)
			}
		})
	}
}
