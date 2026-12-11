package silence

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type fakeNotifier struct {
	slugs []string
	err   error
}

func (f *fakeNotifier) NotifyStopped(_ context.Context, slug string, _ time.Duration) error {
	if f.err != nil {
		return f.err
	}
	f.slugs = append(f.slugs, slug)
	return nil
}

// steady is 200 log times, ten minutes apart and oldest first, ending at last.
func steady(last time.Time) []time.Time {
	times := make([]time.Time, 200)
	for i := range times {
		times[i] = last.Add(-time.Duration(len(times)-1-i) * 10 * time.Minute)
	}
	return times
}

func (f *fixture) mailingRules(n Notifier) *Rules {
	cfg := DefaultRulesConfig()
	cfg.Mode = ModeDryRun
	projects := f.store.Domains().Projects
	return NewRules(cfg, StoreSource{ProjectStore: projects}, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithNotifier(n, projects)
}

func TestAStoppedSenderIsMailedOncePerStop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	broken, quietKey := f.project("broken"), f.project("alive")
	f.logs(broken.ID, steady(now.Add(-12*time.Hour)))
	f.keyUsedAt(broken.ID, "ingest", now.Add(-12*time.Hour))
	// The same silent log stream, with a key used since: the app still sends.
	f.logs(quietKey.ID, steady(now.Add(-12*time.Hour)))
	f.keyUsedAt(quietKey.ID, "ingest", now.Add(-time.Hour))

	n := &fakeNotifier{err: errors.New("smtp down")}
	r := f.mailingRules(n)
	r.Check(ctx, now)
	n.err = nil
	r.Check(ctx, now)
	r.Check(ctx, now.Add(time.Hour))
	f.mailingRules(n).Check(ctx, now.Add(2*time.Hour)) // a restart
	if len(n.slugs) != 1 || n.slugs[0] != "broken" {
		t.Fatalf("mailed = %v, want broken once", n.slugs)
	}

	// The stream comes back and stops again: a new stop, a new mail.
	f.logs(broken.ID, steady(now.Add(48*time.Hour)))
	r.Check(ctx, now.Add(49*time.Hour))
	// Longer than three times the earlier outage, which is now in the history.
	r.Check(ctx, now.Add(150*time.Hour))
	if len(n.slugs) < 2 || n.slugs[1] != "broken" {
		t.Fatalf("mailed = %v, want a second mail for broken", n.slugs)
	}
}

func TestAQuietErrorStreamIsNeverMailed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.project("calm")
	var times []time.Time
	for day := range 20 {
		times = append(times, now.Add(-10*24*time.Hour-time.Duration(day)*24*time.Hour))
	}
	f.events(p.ID, times)

	n := &fakeNotifier{}
	found := f.mailingRules(n).Check(context.Background(), now)
	if len(found) != 1 || found[0].Rule != RuleEvents {
		t.Fatalf("findings = %+v, want the event rule", found)
	}
	if len(n.slugs) != 0 {
		t.Fatalf("mailed = %v, want nothing", n.slugs)
	}
}
