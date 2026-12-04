// Package silence raises an alert when a project that used to report errors stops
// reporting. A broken reporter and a healthy product look the same from the
// error list alone, so the rule is narrow: several distinct issues were active
// in the lookback window and none has been seen for the silence period.
//
// rules.go holds the revised rules from bugbarn#252: a log rule and an event
// rule judged separately, with the key signal as evidence only. They run in dry
// run, logging what would fire; filing an issue per silent project is a later
// step after a week of those lines.
package silence

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/tick"
)

// Config sets the silence rule.
type Config struct {
	// SilentFor is how long a project must have reported nothing.
	SilentFor time.Duration
	// Lookback is the window before SilentFor in which activity counts.
	Lookback time.Duration
	// MinEarlier is how many issues must have been active in that window.
	MinEarlier int
	// Interval is how often the rule is evaluated.
	Interval time.Duration
}

// DefaultConfig alerts after 7 quiet days for projects with 3 or more issues
// active in the 30 days before that.
func DefaultConfig() Config {
	return Config{SilentFor: 7 * 24 * time.Hour, Lookback: 30 * 24 * time.Hour, MinEarlier: 3, Interval: time.Hour}
}

// Source supplies per-project activity counts.
type Source interface {
	ProjectActivity(ctx context.Context, now time.Time, silentFor, lookback time.Duration) ([]domain.ProjectActivity, error)
}

// Notifier delivers the alert for one silent project.
type Notifier interface {
	NotifySilent(ctx context.Context, slug string, silentFor time.Duration) error
}

// State persists which projects were reported as silent.
type State interface {
	SilenceAlerted(ctx context.Context) (map[int64]bool, error)
	SetSilenceAlerted(ctx context.Context, projectID int64, alerted bool) error
}

// Monitor evaluates the silence rule. It alerts once per silent episode; the
// episode ends when the project reports again. The episodes are stored, so a
// restart repeats no alert.
type Monitor struct {
	cfg      Config
	src      Source
	notifier Notifier
	state    State
	log      *slog.Logger

	mu sync.Mutex
}

// New builds a Monitor.
func New(cfg Config, src Source, notifier Notifier, state State, log *slog.Logger) *Monitor {
	return &Monitor{cfg: cfg, src: src, notifier: notifier, state: state, log: log}
}

// Check evaluates every project once.
func (m *Monitor) Check(ctx context.Context) {
	activity, err := m.src.ProjectActivity(ctx, time.Now(), m.cfg.SilentFor, m.cfg.Lookback)
	if err != nil {
		m.log.Error("silence check: read project activity", "error", err)
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	alerted, err := m.state.SilenceAlerted(ctx)
	if err != nil {
		m.log.Error("silence check: read reported projects", "error", err)
		return
	}
	for _, a := range activity {
		if a.Recent > 0 {
			if alerted[a.ProjectID] {
				m.remember(ctx, a.ProjectID, a.Slug, false)
			}
			continue
		}
		if a.Earlier < m.cfg.MinEarlier || alerted[a.ProjectID] {
			continue
		}
		if err := m.notifier.NotifySilent(ctx, a.Slug, m.cfg.SilentFor); err != nil {
			m.log.Error("silence alert delivery failed", "project", a.Slug, "error", err)
			continue
		}
		m.remember(ctx, a.ProjectID, a.Slug, true)
		m.log.Info("silence alert sent", "project", a.Slug, "silent_for", m.cfg.SilentFor.String())
	}
}

func (m *Monitor) remember(ctx context.Context, projectID int64, slug string, alerted bool) {
	if err := m.state.SetSilenceAlerted(ctx, projectID, alerted); err != nil {
		m.log.Error("silence check: store reported project", "project", slug, "error", err)
	}
}

// Start runs Check on the configured interval until ctx ends.
func (m *Monitor) Start(ctx context.Context, wg *sync.WaitGroup) {
	interval := m.cfg.Interval
	if interval <= 0 {
		interval = time.Hour
	}
	tick.Start(ctx, wg, interval, func(time.Time) { m.Check(ctx) })
}
