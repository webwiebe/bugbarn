package storage

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// issueStatusCountsSQL groups on the raw regression_count, which is the second
// column of both count indexes, so the rows come out of the index already
// grouped. Grouping on regression_count > 0 needs a temporary b-tree.
func issueStatusCountsSQL(conditions []string) string {
	query := "SELECT i.status, i.regression_count, COUNT(*) FROM issues i"
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	return query + " GROUP BY i.status, i.regression_count"
}

// IssueStatusCounts counts issues per status for the project or group scope in
// ctx, with the same scope rules as ListIssuesFiltered. Regressed counts open
// issues that came back after a resolve or an until-regression mute; it stays
// set until the issue is resolved again. The grouped query is answered from
// idx_issues_project_status_regression, or idx_issues_status_regression when the
// scope is every project, without touching the table.
func (s *IssueStore) IssueStatusCounts(ctx context.Context) (_ domain.IssueCounts, retErr error) {
	ctx, span := tracing.Tracer().Start(ctx, "storage.IssueStatusCounts")
	defer func() {
		if retErr != nil {
			span.SetStatus(codes.Error, retErr.Error())
		}
		span.End()
	}()
	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok {
		projectID = s.defaultProjectID
	}
	groupIDs, hasGroup := domain.ProjectIDsFromContext(ctx)
	shape := newListShape(domain.IssueFilter{}, projectID == 0, hasGroup, 0)
	conditions, args := issueWhereConditions(domain.IssueFilter{}, shape, projectID, groupIDs)

	query := issueStatusCountsSQL(conditions)
	rows, err := s.queryTimed(ctx, query, args...)
	if err != nil {
		return domain.IssueCounts{}, wrapErr(err, "count issues by status")
	}
	defer rows.Close()

	var counts domain.IssueCounts
	for rows.Next() {
		var status string
		var regressions, n int
		if err := rows.Scan(&status, &regressions, &n); err != nil {
			return domain.IssueCounts{}, wrapErr(err, "scan issue status count")
		}
		counts.All += n
		switch status {
		case "unresolved", "regressed":
			counts.Open += n
			if regressions > 0 || status == "regressed" {
				counts.Regressed += n
			}
		case "resolved":
			counts.Resolved += n
		case "muted":
			counts.Muted += n
		}
	}
	scanErr := rows.Err()
	rows.Close() // before the plan query: see ListIssuesFiltered
	span.SetAttributes(attribute.String("db.plan", s.queryPlanText(ctx, query, args...)))
	rows.annotate(span, s.readDB())
	return counts, wrapErr(scanErr, "count issues by status")
}
