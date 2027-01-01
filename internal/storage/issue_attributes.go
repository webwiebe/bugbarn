package storage

import (
	"context"

	"go.opentelemetry.io/otel/attribute"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// Attribute reads of one issue parse event JSON, so they are bounded.
const (
	issueAttrScan = 20000 // newest stored events of the issue
	issueAttrKeys = 5     // keys per summary
	issueAttrTop  = 25    // values per key
)

// eventAttrPath is the JSON path of an event attribute.
func eventAttrPath(key string) string { return "$.attributes" + logPath(key)[1:] }

// IssueAttributes counts the issue's newest stored events per value of each
// key, most frequent first. Counts add up sample weights, as the issue's own
// count does. Facets hold no counts and are capped per project, so the numbers
// come from the events.
func (s *EventStore) IssueAttributes(ctx context.Context, issueID string, keys []string) (domain.IssueAttributeSummary, error) {
	ctx, span := tracing.Tracer().Start(ctx, "storage.IssueAttributes")
	defer span.End()
	span.SetAttributes(attribute.String("issue_id", issueID))
	out := domain.IssueAttributeSummary{Attributes: []domain.IssueAttribute{}}
	if len(keys) > issueAttrKeys {
		return out, invalidLogQuery("at most 5 attribute keys")
	}
	for _, key := range keys {
		if key == "" || len(key) > logAttrKeyMax {
			return out, invalidLogQuery("attribute key must be 1 to 128 bytes")
		}
	}
	rowID, err := s.IssueRowIDByDisplayID(ctx, issueID)
	if err != nil {
		return out, wrapErr(err, "IssueAttributes")
	}
	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok {
		projectID = s.defaultProjectID
	}
	const newest = `(SELECT event_json, sample_weight, received_at FROM events
		WHERE project_id = ? AND issue_id = ? ORDER BY id DESC LIMIT ?)`

	var weight int
	if err := s.readDB().QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(sample_weight), 0) FROM `+newest, projectID, rowID, issueAttrScan,
	).Scan(&out.Examined, &weight); err != nil {
		return out, wrapErr(err, "issue attributes")
	}
	out.Sampled = weight > out.Examined

	for _, key := range keys {
		attr, err := s.issueAttribute(ctx, key, newest, projectID, rowID)
		if err != nil {
			return out, wrapErr(err, "issue attributes")
		}
		out.Attributes = append(out.Attributes, attr)
	}
	return out, nil
}

func (s *EventStore) issueAttribute(
	ctx context.Context, key, newest string, projectID, rowID int64,
) (domain.IssueAttribute, error) {
	attr := domain.IssueAttribute{Key: key, Values: []domain.IssueAttributeValue{}}
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT v, SUM(sample_weight), MAX(received_at), COUNT(*) OVER ()
		FROM (SELECT CAST(json_extract(event_json, ?) AS TEXT) AS v, sample_weight, received_at FROM `+newest+`)
		WHERE v IS NOT NULL GROUP BY v ORDER BY 2 DESC, v LIMIT ?`,
		eventAttrPath(key), projectID, rowID, issueAttrScan, issueAttrTop)
	if err != nil {
		return attr, wrapErr(err, "issue attribute")
	}
	defer rows.Close()
	for rows.Next() {
		var v domain.IssueAttributeValue
		var seen string
		if err := rows.Scan(&v.Value, &v.Events, &seen, &attr.Distinct); err != nil {
			return attr, wrapErr(err, "issue attribute")
		}
		if v.LastSeen, err = parseTime(seen); err != nil {
			return attr, wrapErr(err, "issue attribute")
		}
		attr.Values = append(attr.Values, v)
	}
	return attr, wrapErr(rows.Err(), "issue attribute")
}
