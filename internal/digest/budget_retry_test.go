package digest

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/logtest"
	"github.com/wiebe-xyz/bugbarn/internal/mailbudget"
)

// overBudgetNotifier is held back by the mail budget for its first `holds`
// attempts, then delivers.
type overBudgetNotifier struct {
	mu       sync.Mutex
	holds    int
	attempts int
}

func (n *overBudgetNotifier) Name() string { return "email" }

func (n *overBudgetNotifier) Send(context.Context, Report) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.attempts++
	if n.attempts <= n.holds {
		return fmt.Errorf("send: %w", mailbudget.ErrOverBudget)
	}
	return nil
}

func (n *overBudgetNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.attempts
}

// A digest the daily mail budget held back is expected behaviour: one WARN, no
// ERROR, and the failure still comes back to the caller.
func TestOverBudgetDeliveryLogsWarnNotError(t *testing.T) {
	log, rec := logtest.New()
	store := &fakeStore{projects: makeProjects(1)}
	errs := Send(context.Background(), log, Config{}, store, []Notifier{&overBudgetNotifier{holds: 1}})
	if len(errs) != 1 {
		t.Fatalf("errs = %v, want the held delivery", errs)
	}
	if n := len(rec.Errors()); n != 0 {
		t.Fatalf("ERROR records = %d, want 0 for an over-budget digest", n)
	}
}

// The budget is a ceiling for the day, not the end of the digest: the held mail
// is offered again at the same hour on the next day, once it goes through it
// is not offered a third time, and the other channels are not resent.
func TestOverBudgetDigestIsRetriedTomorrow(t *testing.T) {
	store := &fakeStore{projects: makeProjects(1)}
	held := &overBudgetNotifier{holds: 1}
	other := &fakeNotifier{nameText: "webhook"}
	day := 24 * time.Hour
	driveTicks(t, baseConfig(), store, []Notifier{held, other},
		base,                  // weekly slot: email held back, webhook delivered
		base.Add(time.Minute), // same hour: no retry
		base.Add(day),         // next day, same hour: email retried and delivered
		base.Add(2*day),       // nothing left to retry
	)
	if got := held.count(); got != 2 {
		t.Errorf("email attempts = %d, want 2 (slot, retry)", got)
	}
	if got := len(other.delivered()); got != 1 {
		t.Errorf("webhook deliveries = %d, want 1 (not resent on the retry)", got)
	}
}

// A retry that is held back again waits for the day after, and a new weekly
// digest takes its place.
func TestOverBudgetRetryKeepsTryingUntilTheNextWeek(t *testing.T) {
	store := &fakeStore{projects: makeProjects(1)}
	held := &overBudgetNotifier{holds: 3}
	day := 24 * time.Hour
	driveTicks(t, baseConfig(), store, []Notifier{held},
		base, base.Add(day), base.Add(2*day), base.Add(3*day), base.Add(4*day),
	)
	if got := held.count(); got != 4 {
		t.Errorf("attempts = %d, want 4 (three holds, then delivered on day 3)", got)
	}
}

func TestRetryDue(t *testing.T) {
	cfg := baseConfig()
	cases := []struct {
		name string
		now  time.Time
		want bool
	}{
		{"same hour next day", base.Add(24 * time.Hour), true},
		{"same hour, 5 minutes later the same day", base.Add(5 * time.Minute), false},
		{"next day, other hour", base.Add(25 * time.Hour), false},
	}
	for _, tc := range cases {
		if got := retryDue(cfg, tc.now, base); got != tc.want {
			t.Errorf("%s: retryDue = %v, want %v", tc.name, got, tc.want)
		}
	}
}
