package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

const issueEventCols = `e.id, e.issue_id, e.fingerprint, e.fingerprint_material, e.fingerprint_explanation_json,
       e.received_at, e.observed_at, e.severity, e.message, e.regressed, e.event_json,
       i.issue_number, COALESCE(p.issue_prefix, '')`

const issueEventJoin = ` FROM events e
JOIN issues i ON i.id = e.issue_id
JOIN projects p ON p.id = i.project_id`

// issueEventsWhere builds the WHERE clause and arguments of ListIssueEvents:
// the issue, the project when one is set, events older than beforeID when it is
// positive, and the attribute values asked for.
func issueEventsWhere(projectID, issueRowID, beforeID int64, attrs ...domain.LogAttrFilter) (string, []any) {
	var conds []string
	var args []any
	if projectID != 0 {
		conds = append(conds, "e.project_id = ?")
		args = append(args, projectID)
	}
	conds = append(conds, "e.issue_id = ?")
	args = append(args, issueRowID)
	if beforeID > 0 {
		conds = append(conds, "e.id < ?")
		args = append(args, beforeID)
	}
	if len(attrs) > 0 {
		// A filter reads event JSON, so it looks at the newest rows of the issue only.
		conds = append(conds, `e.id >= COALESCE((SELECT id FROM events WHERE issue_id = ?
			ORDER BY id DESC LIMIT 1 OFFSET ?), 0)`)
		args = append(args, issueRowID, issueAttrScan-1)
	}
	for _, a := range attrs {
		conds = append(conds, "CAST(json_extract(e.event_json, ?) AS TEXT) = ?")
		args = append(args, eventAttrPath(a.Key), a.Value)
	}
	return "\nWHERE " + strings.Join(conds, " AND "), args
}

func (s *EventStore) ListIssueEvents(ctx context.Context, issueID string, limit int, beforeID int64,
	attrs ...domain.LogAttrFilter,
) ([]domain.Event, bool, error) {
	ctx, span := tracing.Tracer().Start(ctx, "storage.ListIssueEvents")
	defer span.End()
	span.SetAttributes(attribute.String("issue_id", issueID), attribute.Int("limit", limit))
	if err := validLogAttrs(attrs); err != nil {
		return nil, false, wrapErr(err, "ListIssueEvents")
	}
	rowID, err := s.IssueRowIDByDisplayID(ctx, issueID)
	if err != nil {
		return nil, false, wrapErr(err, "ListIssueEvents")
	}

	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok {
		projectID = s.defaultProjectID
	}

	if limit <= 0 {
		limit = 25
	}

	// Fetch one extra row to know whether there are more pages.
	fetch := limit + 1

	where, args := issueEventsWhere(projectID, rowID, beforeID, attrs...)
	rows, err := s.readDB().QueryContext(ctx, `SELECT `+issueEventCols+issueEventJoin+where+`
ORDER BY e.id DESC LIMIT ?`, append(args, fetch)...)
	if err != nil {
		return nil, false, wrapErr(err, "ListIssueEvents")
	}
	defer rows.Close()

	events := []domain.Event{}
	for rows.Next() {
		entry, err := scanEvent(rows)
		if err != nil {
			return nil, false, wrapErr(err, "ListIssueEvents")
		}
		events = append(events, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, false, wrapErr(err, "ListIssueEvents")
	}

	hasMore := len(events) > limit
	if hasMore {
		events = events[:limit]
	}

	// Reverse to ascending order for display.
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}

	return events, hasMore, nil
}

// eventSelect selects an event with its issue number and project prefix, from
// the same columns and join ListIssueEvents reads, so scanEvent matches all of
// them. Callers append the WHERE clause.
const eventSelect = `
SELECT ` + issueEventCols + issueEventJoin

// eventsWhere builds the WHERE clause for an event query: the project clause
// when the caller is scoped to a project, then cond with its args.
func eventsWhere(projectID int64, cond string, args ...any) (string, []any) {
	if projectID == 0 {
		return "\nWHERE " + cond, args
	}
	return "\nWHERE e.project_id = ? AND " + cond, append([]any{projectID}, args...)
}

func (s *EventStore) GetEvent(ctx context.Context, eventID string) (domain.Event, error) {
	ctx, span := tracing.Tracer().Start(ctx, "storage.GetEvent")
	defer span.End()
	span.SetAttributes(attribute.String("event_id", eventID))
	rowID, err := parseID(eventIDPrefix, eventID)
	if err != nil {
		return domain.Event{}, wrapErr(err, "GetEvent")
	}

	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok {
		projectID = s.defaultProjectID
	}

	where, args := eventsWhere(projectID, "e.id = ?", rowID)
	evt, err := scanEvent(s.readDB().QueryRowContext(ctx, eventSelect+where, args...))
	if err != nil {
		return domain.Event{}, wrapNotFound(err, "event not found")
	}
	return evt, nil
}

// LastEventReceivedAt returns the receipt time of the most recently persisted
// event across all projects, or the zero time if no events exist. It is used by
// the ingest-health monitor to detect a stalled write pipeline (no event
// persisted for an unexpectedly long window) — the failure mode behind the
// 2026-06-21 outage, which was invisible because reads kept working.
func (s *EventStore) LastEventReceivedAt(ctx context.Context) (time.Time, error) {
	ctx, span := tracing.Tracer().Start(ctx, "storage.LastEventReceivedAt")
	defer span.End()

	var raw sql.NullString
	if err := s.readDB().QueryRowContext(ctx, `SELECT MAX(received_at) FROM events`).Scan(&raw); err != nil {
		return time.Time{}, wrapErr(err, "query last event time")
	}
	if !raw.Valid {
		return time.Time{}, nil
	}
	return parseTime(raw.String)
}

func (s *EventStore) ListRecentEvents(ctx context.Context, limit int, since time.Time,
	attrs ...domain.LogAttrFilter,
) ([]domain.Event, error) {
	ctx, span := tracing.Tracer().Start(ctx, "storage.ListRecentEvents")
	defer span.End()
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if since.IsZero() {
		since = time.Now().UTC().Add(-15 * time.Minute)
	}

	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok {
		projectID = s.defaultProjectID
	}

	if err := validLogAttrs(attrs); err != nil {
		return nil, wrapErr(err, "ListRecentEvents")
	}
	// since bounds the rows whose JSON a filter reads.
	cond, condArgs := "e.received_at >= ?", []any{formatTime(since.UTC())}
	for _, a := range attrs {
		cond += " AND CAST(json_extract(e.event_json, ?) AS TEXT) = ?"
		condArgs = append(condArgs, eventAttrPath(a.Key), a.Value)
	}
	where, args := eventsWhere(projectID, cond, condArgs...)
	rows, err := s.readDB().QueryContext(ctx, eventSelect+where+`
ORDER BY e.received_at DESC, e.id DESC
LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, wrapErr(err, "ListRecentEvents")
	}
	defer rows.Close()

	events := []domain.Event{}
	for rows.Next() {
		entry, err := scanEvent(rows)
		if err != nil {
			return nil, wrapErr(err, "ListRecentEvents")
		}
		events = append(events, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapErr(err, "ListRecentEvents")
	}
	return events, nil
}

// eventEnvironment is the environment attribute the event named, or the empty string.
func eventEnvironment(e event.Event) string {
	environment, _ := e.Attributes["environment"].(string)
	return environment
}

// insertEventSQL stores one event row; the arguments follow the column order.
const insertEventSQL = `
INSERT INTO events (
	project_id,
	issue_id,
	fingerprint,
	fingerprint_material,
	fingerprint_explanation_json,
	received_at,
	observed_at,
	severity,
	message,
	regressed,
	event_json,
	sample_weight,
	environment
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

func (s *core) insertEvent(
	ctx context.Context, tx *sql.Tx, projectID int64, issueID int64, issueDisplayID string,
	regressed bool, sampleWeight int64, processed event.ProcessedEvent,
) (domain.Event, error) {
	payload, err := marshalEvent(processed.Event)
	if err != nil {
		return domain.Event{}, wrapErr(err, "insertEvent")
	}

	receivedAt, observedAt := eventTimestamps(processed.Event)

	res, err := tx.ExecContext(ctx, insertEventSQL,
		projectID,
		issueID,
		processed.Fingerprint,
		processed.FingerprintMaterial,
		mustMarshalStrings(processed.FingerprintExplanation),
		formatTime(receivedAt),
		formatTime(observedAt),
		processed.Event.Severity,
		processed.Event.Message,
		boolToInt(regressed),
		payload,
		sampleWeight,
		eventEnvironment(processed.Event),
	)
	if err != nil {
		return domain.Event{}, wrapErr(err, "insertEvent")
	}

	eventRowID, err := res.LastInsertId()
	if err != nil {
		return domain.Event{}, wrapErr(err, "insertEvent")
	}

	return domain.Event{
		ID:                     formatID(eventIDPrefix, eventRowID),
		IssueID:                issueDisplayID,
		Fingerprint:            processed.Fingerprint,
		FingerprintMaterial:    processed.FingerprintMaterial,
		FingerprintExplanation: processed.FingerprintExplanation,
		ReceivedAt:             receivedAt,
		ObservedAt:             observedAt,
		Severity:               processed.Event.Severity,
		Message:                processed.Event.Message,
		Regressed:              regressed,
		Payload:                processed.Event,
	}, nil
}

func scanEvent(scanner interface {
	Scan(dest ...any) error
}) (domain.Event, error) {
	var (
		id             int64
		issueID        int64
		entry          domain.Event
		payload        []byte
		explanationRaw []byte
		receivedAt     string
		observedAt     string
		regressed      int
		issueNumber    int
		issuePrefix    string
	)
	if err := scanner.Scan(
		&id,
		&issueID,
		&entry.Fingerprint,
		&entry.FingerprintMaterial,
		&explanationRaw,
		&receivedAt,
		&observedAt,
		&entry.Severity,
		&entry.Message,
		&regressed,
		&payload,
		&issueNumber,
		&issuePrefix,
	); err != nil {
		return domain.Event{}, wrapErr(err, "scanEvent")
	}
	if err := unmarshalStringSlice(explanationRaw, &entry.FingerprintExplanation); err != nil {
		return domain.Event{}, wrapErr(err, "scanEvent")
	}
	if err := json.Unmarshal(payload, &entry.Payload); err != nil {
		return domain.Event{}, wrapErr(err, "scanEvent")
	}
	parsedReceivedAt, err := parseTime(receivedAt)
	if err != nil {
		return domain.Event{}, wrapErr(err, "scanEvent")
	}
	parsedObservedAt, err := parseTime(observedAt)
	if err != nil {
		return domain.Event{}, wrapErr(err, "scanEvent")
	}
	entry.ReceivedAt = parsedReceivedAt
	entry.ObservedAt = parsedObservedAt
	entry.Regressed = regressed != 0
	entry.ID = formatID(eventIDPrefix, id)
	entry.IssueID = displayIssueID(issuePrefix, issueNumber, issueID)
	return entry, nil
}

func eventTimestamps(evt event.Event) (time.Time, time.Time) {
	receivedAt := evt.ReceivedAt
	if receivedAt.IsZero() {
		receivedAt = issueSeenAt(evt)
	}
	observedAt := evt.ObservedAt
	if observedAt.IsZero() {
		observedAt = receivedAt
	}
	return receivedAt.UTC(), observedAt.UTC()
}
