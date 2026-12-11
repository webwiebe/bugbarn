// Package ingesthealth watches the ingest write pipeline for liveness and makes
// a stall loud instead of silent. The 2026-06-21 outage went unnoticed for ~5
// days because reads kept serving a stale database while no events were being
// persisted: the dashboard looked healthy. This monitor samples how long since
// the last event was persisted, how deep the Redis write queue is and whether it
// drains, the writer spool and the size of the SQLite WAL, and surfaces them:
//
//   - a Snapshot the detailed health endpoint folds in, so the external Health
//     Check probe gets a 503 when ingest stalls (a channel that does not depend
//     on the wedged write path);
//   - OTel gauges for dashboards/alerting;
//   - out-of-band Notifiers (webhook, SMTP) that carry the alert off the box
//     without touching the write queue or the store;
//   - throttled ERROR logs, which selflog reports to BugBarn itself (best effort:
//     during a total wedge the self-report queues too, so the health probe and
//     the notifiers are the authoritative signals).
//
// The self-report path is circular by construction — it announces that ingest is
// broken by way of ingest, and a 2026-07-16 backlog hid a stall for ~13h because
// the alert sat behind 103k queued items. Everything above except the ERROR log
// is deliberately independent of the pipeline it watches.
package ingesthealth

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/metric"
)

// Deps are the data sources the monitor samples. QueueDepth may be nil (e.g. a
// writer not fronted by a Redis queue), in which case the backlog check is
// skipped. QueueHead may be nil, in which case a non-empty queue behind a stale
// last event counts as a stall on its depth alone. dbPath, when non-empty, locates the SQLite file whose "-wal" sibling
// is measured. SpoolBacklog may be nil (no access to the writer's spool), in
// which case the spool worker check is skipped.
type Deps struct {
	LastEventAt  func(ctx context.Context) (time.Time, error)
	QueueDepth   func(ctx context.Context) (int64, error)
	QueueHead    func(ctx context.Context) (QueueHead, error)
	SpoolBacklog func(ctx context.Context) (SpoolBacklog, error)
	DBPath       string
}

// Monitor samples ingest liveness on a cadence and publishes a Snapshot.
type Monitor struct {
	cfg    Config
	deps   Deps
	logger *slog.Logger
	now    func() time.Time

	snap atomic.Pointer[Snapshot]

	mu        sync.Mutex
	lastAlert time.Time
	// streak counts consecutive unhealthy samples; only the sample loop
	// touches it.
	streak int
	// spoolClearAt is the last sample that found the spool empty, or the
	// first sample; only the sample loop touches it.
	spoolClearAt time.Time
	// lastHeadID is the oldest queue entry at the previous sample, empty when
	// the queue was empty or unread; only the sample loop touches it.
	lastHeadID string
	// lastEventFails, queueFails and headFails count consecutive failed reads;
	// only the sample loop touches them.
	lastEventFails, queueFails, headFails int

	notifiers []Notifier

	reg metric.Registration
}

// AddNotifier registers an out-of-band alert channel. Nil notifiers are ignored
// so callers can pass an unconfigured channel straight through. Call before
// Start; notifiers are read by the sample loop.
func (m *Monitor) AddNotifier(notifiers ...Notifier) {
	for _, n := range notifiers {
		if isNilNotifier(n) {
			continue
		}
		m.notifiers = append(m.notifiers, n)
	}
}

// isNilNotifier reports whether n carries no value. The constructors return a
// typed nil pointer when a channel is unconfigured, and a nil pointer in an
// interface is not == nil — so a plain nil check is not enough.
func isNilNotifier(n Notifier) bool {
	if n == nil {
		return true
	}
	v := reflect.ValueOf(n)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// New builds a monitor. logger may be nil. now may be nil (defaults to
// time.Now); it exists for tests.
func New(cfg Config, deps Deps, logger *slog.Logger) *Monitor {
	if logger == nil {
		logger = slog.Default()
	}
	m := &Monitor{
		cfg:    cfg.withDefaults(),
		deps:   deps,
		logger: logger.With("component", "ingest-health"),
		now:    time.Now,
	}
	empty := &Snapshot{}
	m.snap.Store(empty)
	return m
}

// Snapshot returns the most recent sample.
func (m *Monitor) Snapshot() Snapshot {
	return *m.snap.Load()
}

// Start registers gauges and runs the sample loop until ctx is canceled. It
// performs one sample immediately so the snapshot is populated before the first
// tick. Safe to run as a goroutine.
func (m *Monitor) Start(ctx context.Context) {
	m.registerGauges()
	defer m.unregisterGauges()

	m.sample(ctx)
	t := time.NewTicker(m.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.sample(ctx)
		}
	}
}

// readFailureErrorAfter is how many consecutive failed reads of one signal
// turn the log line into an error. A single failure (a SQLite locking protocol
// error while the writer checkpoints, a canceled shutdown) leaves one sample
// without that signal and the next tick reads it again, so nothing is lost.
const readFailureErrorAfter = 3

func (m *Monitor) logReadFailure(ctx context.Context, fails *int, msg string, err error) {
	*fails++
	level := slog.LevelWarn
	if *fails >= readFailureErrorAfter && ctx.Err() == nil {
		level = slog.LevelError
	}
	m.logger.Log(ctx, level, msg, "error", err, "consecutive_failures", *fails)
}

// sample collects the raw signals, evaluates health, stores the snapshot, and
// emits a throttled log when unhealthy.
func (m *Monitor) sample(ctx context.Context) {
	now := m.now().UTC()
	snap := Snapshot{Sampled: true, SampledAt: now, Healthy: true}

	if m.deps.LastEventAt != nil {
		last, err := m.deps.LastEventAt(ctx)
		if err != nil {
			m.logReadFailure(ctx, &m.lastEventFails, "ingest-health: query last event time", err)
		} else if m.lastEventFails = 0; last.IsZero() {
			// No events ever persisted — treat as "no data" rather than stalled,
			// so a fresh deployment is not flagged.
			snap.HasEvents = false
		} else {
			snap.HasEvents = true
			snap.LastEventAt = last.UTC()
			snap.LastEventAgeSeconds = now.Sub(last).Seconds()
		}
	}

	if m.deps.QueueDepth != nil {
		depth, err := m.deps.QueueDepth(ctx)
		if err != nil {
			m.logReadFailure(ctx, &m.queueFails, "ingest-health: query queue depth", err)
		} else {
			m.queueFails = 0
			snap.QueueDepthKnown = true
			snap.QueueDepth = depth
		}
	}

	m.sampleQueueHead(ctx, &snap, now)
	m.sampleSpool(ctx, &snap, now)

	if m.deps.DBPath != "" {
		if info, err := os.Stat(m.deps.DBPath + "-wal"); err == nil {
			snap.WALSizeBytes = info.Size()
		}
	}

	m.evaluate(&snap, now)
	m.confirm(&snap)

	m.snap.Store(&snap)
	m.maybeAlert(ctx, snap)
}

// evaluate applies the health rules to a freshly gathered snapshot. It runs
// after every signal is collected because the staleness verdict depends on the
// write-queue depth.
//
// Staleness on its own is ambiguous: "no event persisted recently" is a stall
// only when events are actually arriving and failing to drain. On an idle
// instance — staging and testing sit quiet for hours or days between deploys —
// no traffic is the normal state, not an outage. Treating that as unhealthy
// produced a flood of false "ingest pipeline unhealthy" alerts (155/day across
// the two non-prod boxes) while every one had queue_depth 0 and an empty WAL.
//
// So a stale last-event is only a stall when the write queue corroborates it
// (it holds entries and is not draining, see queueNotDraining), or when the
// queue depth is unknown — a monolith with no queue to consult, where staleness
// is the only signal available and the original silent-outage protection must be
// preserved. A known-empty queue behind a stale last-event is idle, and so is a
// queue that held a different log or metrics batch at each sample.
func (m *Monitor) evaluate(snap *Snapshot, now time.Time) {
	if m.cfg.StaleAfter > 0 && snap.HasEvents {
		if age := now.Sub(snap.LastEventAt); age > m.cfg.StaleAfter {
			switch {
			case snap.QueueDepthKnown && snap.QueueDepth == 0:
				// Idle: nothing is waiting to be persisted. Not a stall.
			case snap.QueueDepthKnown && !m.queueNotDraining(*snap):
				// The consumer is taking entries; no error event is among them.
			case snap.QueueDepthKnown:
				snap.Healthy = false
				snap.Reasons = append(snap.Reasons, fmt.Sprintf(
					"events queued but not persisted for %s (queue depth %d, threshold %s)",
					age.Round(time.Second), snap.QueueDepth, m.cfg.StaleAfter))
			default:
				// No queue visibility (monolith): fall back to staleness alone.
				snap.Healthy = false
				snap.Reasons = append(snap.Reasons, fmt.Sprintf(
					"no event persisted for %s (threshold %s)",
					age.Round(time.Second), m.cfg.StaleAfter))
			}
		}
	}

	if m.cfg.MaxQueueDepth > 0 && snap.QueueDepthKnown && snap.QueueDepth > m.cfg.MaxQueueDepth {
		snap.Healthy = false
		snap.Reasons = append(snap.Reasons, fmt.Sprintf(
			"write-queue backlog %d over threshold %d", snap.QueueDepth, m.cfg.MaxQueueDepth))
	}

	m.evaluateSpool(snap)
}

// confirm holds back an unhealthy verdict until it has held for
// ConfirmSamples consecutive samples. Until then the snapshot stays healthy and
// the reasons go out at WARN, which stays in the local log and is not reported
// to BugBarn, so a transient condition is still visible in the pod's log.
func (m *Monitor) confirm(snap *Snapshot) {
	if snap.Healthy {
		if m.streak > 0 {
			m.logger.Info("ingest-health: recovered",
				"environment", m.cfg.Environment,
				"unhealthy_samples", m.streak,
				"alerted", m.streak >= m.cfg.ConfirmSamples,
				"queue_depth", snap.QueueDepth,
				"queue_depth_known", snap.QueueDepthKnown,
				"last_event_age_seconds", snap.LastEventAgeSeconds)
		}
		m.streak = 0
		return
	}
	m.streak++
	snap.UnhealthySamples = m.streak
	if m.streak >= m.cfg.ConfirmSamples {
		return
	}
	attrs := []any{
		"environment", m.cfg.Environment,
		"reasons", snap.Reasons,
		"unhealthy_samples", m.streak,
		"confirm_samples", m.cfg.ConfirmSamples,
		"last_event_age_seconds", snap.LastEventAgeSeconds,
	}
	attrs = append(attrs, queueLogAttrs(*snap)...)
	m.logger.Warn("ingest-health: unhealthy sample, waiting for confirmation",
		append(attrs, spoolLogAttrs(*snap)...)...)
	snap.Healthy = true
	snap.Reasons = nil
}

// maybeAlert logs at ERROR when unhealthy, throttled to AlertEvery so a sustained
// outage does not spam (and re-report to BugBarn) every interval. A WAL over the
// warn threshold logs at WARN regardless of overall health, as an early signal.
func (m *Monitor) maybeAlert(ctx context.Context, snap Snapshot) {
	if snap.Healthy {
		if m.cfg.WarnWALBytes > 0 && snap.WALSizeBytes > m.cfg.WarnWALBytes {
			m.logger.Warn("ingest-health: WAL above warning threshold",
				"wal_bytes", snap.WALSizeBytes, "threshold_bytes", m.cfg.WarnWALBytes)
		}
		return
	}

	m.mu.Lock()
	throttled := !m.lastAlert.IsZero() && m.now().Sub(m.lastAlert) < m.cfg.AlertEvery
	if !throttled {
		m.lastAlert = m.now()
	}
	m.mu.Unlock()
	if throttled {
		return
	}

	attrs := []any{
		"environment", m.cfg.Environment,
		"reasons", snap.Reasons,
		"unhealthy_samples", snap.UnhealthySamples,
		"last_event_at", snap.LastEventAt,
		"last_event_age_seconds", snap.LastEventAgeSeconds,
		"wal_bytes", snap.WALSizeBytes,
	}
	attrs = append(attrs, queueLogAttrs(snap)...)
	m.logger.Error("ingest pipeline unhealthy", append(attrs, spoolLogAttrs(snap)...)...)
	m.notify(ctx, snap)
}

// notify fans the alert out over every configured out-of-band channel. It runs
// on the sample goroutine, bounded by NotifyTimeout, and never lets one dead
// channel stop another: a stalled SMTP server must not swallow the webhook.
func (m *Monitor) notify(ctx context.Context, snap Snapshot) {
	if len(m.notifiers) == 0 {
		return
	}
	// Bounded so a black-holed SMTP host cannot wedge the sample loop; derived
	// from ctx so shutdown aborts delivery rather than waiting it out.
	ctx, cancel := context.WithTimeout(ctx, m.cfg.NotifyTimeout)
	defer cancel()

	var wg sync.WaitGroup
	for _, n := range m.notifiers {
		wg.Add(1)
		go func(n Notifier) {
			defer wg.Done()
			if err := n.Notify(ctx, m.cfg.Environment, snap); err != nil {
				// WARN, not ERROR: an ERROR here would be self-reported through
				// the very pipeline that is already stalled, adding queue
				// pressure and no signal.
				m.logger.Warn("ingest-health: out-of-band alert failed",
					"channel", n.Name(), "error", err)
				return
			}
			m.logger.Info("ingest-health: out-of-band alert sent", "channel", n.Name())
		}(n)
	}
	wg.Wait()
}
