package ingesthealth

import (
	"context"
	"time"
)

// QueueHead is the oldest entry waiting on the write queue, the one the
// consumer takes next.
type QueueHead struct {
	// ID differs between any two entries. Empty means the queue is empty.
	ID string
	// ReceivedAt is when the entry's oldest item was received. Zero when the
	// entry does not say.
	ReceivedAt time.Time
}

// sampleQueueHead records what the oldest queued entry says about the consumer:
// whether it is the one the previous sample saw, and how long it has waited.
// The depth alone cannot tell a stuck entry from a different one at every
// sample (bugbarn#301).
func (m *Monitor) sampleQueueHead(ctx context.Context, snap *Snapshot, now time.Time) {
	previous := m.lastHeadID
	m.lastHeadID = ""
	if m.deps.QueueHead == nil || !snap.QueueDepthKnown || snap.QueueDepth == 0 {
		return
	}
	head, err := m.deps.QueueHead(ctx)
	if err != nil {
		m.logReadFailure(ctx, &m.headFails, "ingest-health: query oldest queue entry", err)
		return
	}
	m.headFails = 0
	m.lastHeadID = head.ID
	snap.QueueHeadKnown = true
	snap.QueueHeadUnchanged = head.ID != "" && head.ID == previous
	if !head.ReceivedAt.IsZero() {
		snap.QueueHeadAgeSeconds = now.Sub(head.ReceivedAt).Seconds()
	}
}

// queueNotDraining reports whether a non-empty queue shows that the consumer is
// not working it off: the oldest entry has not been taken since the previous
// sample, or it has waited longer than StaleAfter while others were taken. When
// the oldest entry cannot be read, the depth is all there is and counts.
func (m *Monitor) queueNotDraining(snap Snapshot) bool {
	if !snap.QueueHeadKnown {
		return true
	}
	return snap.QueueHeadUnchanged || snap.QueueHeadAgeSeconds > m.cfg.StaleAfter.Seconds()
}

// queueLogAttrs are the queue fields of an unhealthy or recovery log line.
func queueLogAttrs(snap Snapshot) []any {
	return []any{
		"queue_depth", snap.QueueDepth,
		"queue_depth_known", snap.QueueDepthKnown,
		"queue_head_known", snap.QueueHeadKnown,
		"queue_head_unchanged", snap.QueueHeadUnchanged,
		"queue_head_age_seconds", snap.QueueHeadAgeSeconds,
	}
}
