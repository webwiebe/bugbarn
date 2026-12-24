package storage

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// PersistProcessedEvent stores a processed event and upserts the related issue.
// It returns the upserted issue, the stored event, a flag indicating whether this
// was a brand-new issue, a flag indicating whether the issue regressed, and any error.
func (s *core) PersistProcessedEvent(
	ctx context.Context, processed event.ProcessedEvent,
) (domain.Issue, domain.Event, bool, bool, error) {
	ctx, span := tracing.Tracer().Start(ctx, "storage.PersistProcessedEvent",
		trace.WithAttributes(attribute.String("fingerprint", processed.Fingerprint)),
	)
	defer span.End()

	if s == nil || s.db == nil {
		span.SetStatus(codes.Error, "storage is nil")
		return domain.Issue{}, domain.Event{}, false, false, errors.New("storage is nil")
	}

	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok {
		projectID = s.defaultProjectID
	}
	span.SetAttributes(attribute.Int64("project_id", projectID))

	sampleAfter := s.sampleAfterFor(ctx, projectID)

	// The issue upsert, its event row and the facet projection commit together.
	// Separate transactions let a failure after the upsert leave the issue
	// counted with no event or facets, and the retry then counted it again.
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return persistFailed(span, err)
	}
	defer tx.Rollback()

	issue, issueID, regressed, err := s.upsertIssueTraced(ctx, tx, projectID, processed)
	if err != nil {
		return persistFailed(span, err)
	}

	if regressed {
		s.recordRegression(ctx, tx, projectID, issueID, issue.LastRegressedAt)
	}

	isNew := issue.EventCount == 1 && !regressed

	// Sampling decision. issue.EventCount was incremented by the upsert above and
	// is the issue's lifetime total, so it is the only input the ladder needs.
	// Skipping the event row leaves the issue itself untouched: the count stays
	// exact, alerts read it rather than counting rows, the regression row is
	// already written, and the facet projection does not depend on an event row.
	// The issue also keeps representative_event_json, so there is always a full
	// example payload to look at.
	keep, weight := sampleFor(int64(issue.EventCount), sampleAfter)
	var eventRow domain.Event
	if keep {
		if eventRow, err = s.insertEventTraced(ctx, tx, projectID, issueID, issue.ID, regressed, weight, processed); err != nil {
			return persistFailed(span, err)
		}
	} else {
		span.SetAttributes(attribute.Bool("sampled_out", true))
	}

	if err := persistFacetsFor(ctx, tx, projectID, issueID, processed.Event); err != nil {
		return persistFailed(span, err)
	}
	if err := commitWrite(ctx, tx); err != nil {
		return persistFailed(span, err)
	}

	// Both lookups below use other connections, so they wait for the commit:
	// the write pool holds one connection and the transaction owned it.
	issue.ProjectSlug = s.projectSlugByID(ctx, projectID)
	s.ensureRelease(ctx, projectID, processed.Event)

	span.SetAttributes(attribute.Bool("is_new", isNew), attribute.Bool("regressed", regressed))
	return issue, eventRow, isNew, regressed, nil
}

// persistFailed marks the span failed and returns PersistProcessedEvent's
// error result: no issue, no event, and the error wrapped for the caller.
func persistFailed(span trace.Span, err error) (domain.Issue, domain.Event, bool, bool, error) {
	span.SetStatus(codes.Error, err.Error())
	return domain.Issue{}, domain.Event{}, false, false, wrapErr(err, "PersistProcessedEvent")
}

// insertEventTraced runs insertEvent under its own span.
func (s *core) insertEventTraced(
	ctx context.Context, tx *sql.Tx, projectID, issueRowID int64, issueID string, regressed bool, weight int64,
	processed event.ProcessedEvent,
) (domain.Event, error) {
	_, span := tracing.Tracer().Start(ctx, "storage.InsertEvent")
	defer span.End()
	row, err := s.insertEvent(ctx, tx, projectID, issueRowID, issueID, regressed, weight, processed)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
	}
	return row, err
}

// upsertIssueTraced runs upsertIssue under its own span.
func (s *core) upsertIssueTraced(
	ctx context.Context, tx *sql.Tx, projectID int64, processed event.ProcessedEvent,
) (domain.Issue, int64, bool, error) {
	_, span := tracing.Tracer().Start(ctx, "storage.UpsertIssue")
	defer span.End()
	issue, issueID, regressed, err := s.upsertIssue(ctx, tx, projectID, processed)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return domain.Issue{}, 0, false, wrapErr(err, "upsertIssueTraced")
	}
	span.SetAttributes(attribute.String("issue_id", issue.ID), attribute.Bool("regressed", regressed))
	return issue, issueID, regressed, nil
}

// recordRegression writes the regression_events row. It is best-effort: a
// failure is logged and does not fail the persist.
func (s *core) recordRegression(ctx context.Context, tx *sql.Tx, projectID, issueID int64, at time.Time) {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO regression_events (project_id, issue_id, regressed_at) VALUES (?, ?, ?)`,
		projectID, issueID, formatTime(at),
	); err != nil {
		slog.WarnContext(ctx, "storage: failed to record regression_event", "error", err)
	}
}

// persistFacetsFor writes the facet projection for an issue: the curated key
// set and the flattened payload, through one writer with one set of caps. It runs whether or not the event itself was
// stored — a sampled-out event still tells us the issue was seen on this host,
// in this environment, on this release, and that is exactly the kind of fact the
// projection exists to answer.
func persistFacetsFor(ctx context.Context, tx *sql.Tx, projectID, issueID int64, evt event.Event) error {
	_, facetSpan := tracing.Tracer().Start(ctx, "storage.InsertFacets")
	defer facetSpan.End()

	if err := projectFacetsIn(ctx, tx, projectID, issueID, eventFacetRows(evt)); err != nil {
		facetSpan.SetStatus(codes.Error, err.Error())
		return wrapErr(err, "persistFacetsFor")
	}
	return nil
}

// projectSlugByID returns the project's slug for a persisted issue. It is
// best-effort: a lookup failure yields an empty slug (and a warning) rather
// than failing the persist, since the slug is cosmetic to the write path and
// only decorates the published event. The lookup is a primary-key hit, so it
// adds negligible cost to ingest.
func (s *core) projectSlugByID(ctx context.Context, projectID int64) string {
	var slug string
	if err := s.readDB().QueryRowContext(ctx,
		`SELECT slug FROM projects WHERE id = ?`, projectID).Scan(&slug); err != nil {
		slog.WarnContext(ctx, "storage: failed to look up project slug for issue event",
			"project_id", projectID, "error", err)
		return ""
	}
	return slug
}
