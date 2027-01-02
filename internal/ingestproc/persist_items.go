package ingestproc

import (
	"context"
	"encoding/base64"
	"log/slog"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/logparse"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
	"github.com/wiebe-xyz/bugbarn/internal/spool"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// consumerMaxRetries bounds in-memory retries for a transient persist failure
// before the item is dropped and its entry acked. A persist error that
// outlasts the retries is a final disposition: replaying it on every start
// would not fix the database.
const consumerMaxRetries = 5

// itemPersister stores one queue item (an event or a log batch) and labels
// what became of it. The Consumer owns the queue, acks and shutdown requeue;
// this owns persistence, project resolution and the transient-failure retries.
type itemPersister struct {
	proc *Processor
	logs LogInserter
	// checkIns stores queued monitor check-ins; nil drops them.
	checkIns CheckInRecorder
	// pageViews stores queued page views; nil drops them.
	pageViews PageViewStore
	logger    *slog.Logger
}

// resolveProject resolves the item's project, retrying transient failures the
// same way the log insert below does.
//
// These two cases used to collapse into one silent drop of accepted log data
// (BS2-103's sibling, BS2-120), even though only one of them is permanent:
//
//   - no slug at all — unroutable, since no amount of retrying invents a
//     project to attach the logs to;
//   - slug present but resolution failed — a database blip, exactly the class
//     the insert retries. Dropping here while retrying there was simply
//     inconsistent, and it discarded data we had already accepted.
//
// Returns ok=false with the outcome label to report when the item cannot be
// resolved; outcomeResolveError is deliberately not a final disposition, so a
// shutdown hands the item back to the queue instead of eating it.
func (p *itemPersister) resolveProject(ctx context.Context, item queue.Item) (domain.Project, itemOutcome, bool) {
	if item.ProjectSlug == "" {
		// Error, not warn: this discards accepted log data, and selflog only
		// self-reports at >= Error — at Warn the loss stays invisible.
		p.logger.Error("dropping log item: no project slug",
			"ingest_id", item.IngestID, "received_at", item.ReceivedAt)
		return domain.Project{}, outcomeDropped, false
	}
	for attempt := 1; attempt <= consumerMaxRetries; attempt++ {
		if proj, ok := p.proc.EnsureProjectForIngest(ctx, item.ProjectSlug); ok {
			return proj, "", true
		}
		if ctx.Err() != nil {
			return domain.Project{}, outcomeTransientDrop, false
		}
		if attempt < consumerMaxRetries && !waitBackoff(ctx, attempt) {
			return domain.Project{}, outcomeTransientDrop, false
		}
	}
	p.logger.Error("dropping log item: project unresolved after retries",
		"project", item.ProjectSlug, "ingest_id", item.IngestID, "attempts", consumerMaxRetries)
	return domain.Project{}, outcomeResolveError, false
}

// waitBackoff sleeps attempt*attempt*100ms before the next retry and reports
// whether it slept the whole time; false means ctx ended first. The retry
// loops differ in what they check before and after, so they stay separate.
func waitBackoff(ctx context.Context, attempt int) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(time.Duration(attempt*attempt) * 100 * time.Millisecond):
		return true
	}
}

// persistEvent persists a single event item and returns a short outcome label
// for telemetry (success, parse_error, persist_error, transient_drop,
// decode_error).
func (p *itemPersister) persistEvent(ctx context.Context, item queue.Item) itemOutcome {
	body, err := base64.StdEncoding.DecodeString(item.BodyBase64)
	if err != nil {
		p.logger.Error("decode event body", "ingest_id", item.IngestID, "error", err)
		return outcomeDecodeError
	}
	record := spool.Record{
		IngestID:      item.IngestID,
		ReceivedAt:    item.ReceivedAt,
		ContentType:   item.ContentType,
		ContentLength: int64(len(body)),
		BodyBase64:    item.BodyBase64,
		ProjectSlug:   item.ProjectSlug,
	}

	for attempt := 1; attempt <= consumerMaxRetries; attempt++ {
		res := p.proc.PersistRecord(ctx, record)
		switch res.Outcome {
		case OutcomeSuccess:
			return outcomeSuccess
		case OutcomeHeld:
			return outcomeHeld
		case OutcomeParseError:
			p.logger.Error("drop unparseable event", "ingest_id", item.IngestID, "error", res.Err)
			return outcomeParseError
		case OutcomePersistError:
			// On shutdown the caller requeues this item, so it is not dropped
			// and must not be reported as an error — that log is what filed
			// BS2-103 against us on every deploy.
			if ctx.Err() == nil {
				p.logger.Error("drop event after persist error", "ingest_id", item.IngestID, "error", res.Err)
			}
			return outcomePersistError
		case OutcomeTransient:
			if ctx.Err() != nil {
				return outcomeTransientDrop
			}
			p.logger.Info("transient persist failure, retrying", "ingest_id", item.IngestID, "attempt", attempt, "error", res.Err)
			if !waitBackoff(ctx, attempt) {
				return outcomeTransientDrop
			}
		}
	}
	p.logger.Error("drop event after exhausting retries", "ingest_id", item.IngestID)
	return outcomeRetryExhausted
}

// persistLog persists a single log item and returns a short outcome label for
// telemetry (success, dropped, empty, decode_error, insert_error,
// retry_exhausted).
func (p *itemPersister) persistLog(ctx context.Context, item queue.Item) itemOutcome {
	if p.logs == nil {
		p.logger.Warn("dropping log item: no log inserter configured", "project", item.ProjectSlug)
		return outcomeDropped
	}
	body, err := base64.StdEncoding.DecodeString(item.BodyBase64)
	if err != nil {
		p.logger.Error("decode log body", "project", item.ProjectSlug, "error", err)
		return outcomeDecodeError
	}
	proj, outcome, ok := p.resolveProject(ctx, item)
	if !ok {
		return outcome
	}
	// Project pending admin approval: park the raw log payload for replay on
	// approval instead of inserting it.
	if proj.Status == "pending" {
		held := storage.HeldRecord{
			ProjectID:   proj.ID,
			Slug:        item.ProjectSlug,
			Kind:        storage.HeldKindLog,
			IngestID:    item.IngestID,
			ReceivedAt:  item.ReceivedAt,
			ContentType: item.ContentType,
			BodyBase64:  item.BodyBase64,
		}
		return p.retryHold(ctx, item.ProjectSlug, func() error { return p.proc.Hold(ctx, held) })
	}
	projectID := proj.ID
	entries := logparse.ParseBody(body, item.ContentType, projectID)
	if len(entries) == 0 {
		return outcomeEmpty
	}
	return p.insertLogs(ctx, item.ProjectSlug, entries)
}

// retryHold runs hold the way insertLogs runs an insert: a transient failure
// retries with a growing backoff, any other failure drops the item. A log for a
// pending project is the only copy once the queue entry is acked, so a busy
// database must not lose it.
func (p *itemPersister) retryHold(ctx context.Context, slug string, hold func() error) itemOutcome {
	for attempt := 1; attempt <= consumerMaxRetries; attempt++ {
		err := hold()
		if err == nil {
			return outcomeHeld
		}
		if !storage.IsTransient(err) {
			return outcomeHoldError
		}
		if ctx.Err() != nil || !waitBackoff(ctx, attempt) {
			return outcomeTransientDrop
		}
	}
	p.logger.Error("drop held log after exhausting retries", "project", slug)
	return outcomeRetryExhausted
}

// insertLogs inserts the entries, retrying a transient failure with a growing
// backoff, and returns the outcome label persistLog reports.
func (p *itemPersister) insertLogs(ctx context.Context, slug string, entries []domain.LogEntry) itemOutcome {
	for attempt := 1; attempt <= consumerMaxRetries; attempt++ {
		err := p.logs.Insert(ctx, entries)
		if err == nil {
			return outcomeSuccess
		}
		if !storage.IsTransient(err) {
			p.logger.Error("drop logs after insert error", "project", slug, "count", len(entries), "error", err)
			return outcomeInsertError
		}
		if ctx.Err() != nil {
			return outcomeTransientDrop
		}
		if !waitBackoff(ctx, attempt) {
			return outcomeTransientDrop
		}
	}
	p.logger.Error("drop logs after exhausting retries", "project", slug, "count", len(entries))
	return outcomeRetryExhausted
}
