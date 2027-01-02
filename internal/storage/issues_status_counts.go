package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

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
	scope := issueScopeFromContext(ctx, s.defaultProjectID)
	shape := newListShape(domain.IssueFilter{}, scope.allProjects(), scope.hasGroup(), 0)
	conditions, args := issueWhereConditions(domain.IssueFilter{}, shape, scope)

	query := issueStatusCountsSQL(conditions)
	if environment := domain.EnvironmentFromContext(ctx); environment != "" {
		// The same join as the list's environment filter, so both agree.
		from, fromArgs := buildIssueFromClause([]facetFilter{{AttributeEnvironmentFacetKey, environment}}, scope)
		query = strings.Replace(query, "FROM issues i", "FROM "+from, 1)
		args = append(fromArgs, args...)
	}
	// The version is read before the counts: a change that lands in between
	// leaves the entry on the old version, and the next call counts again.
	key := fmt.Sprintf("%s %v", query, args)
	version, versioned := s.issueCountsVersion(ctx)
	if versioned {
		if cached, ok := s.statusCounts.get(key, version); ok {
			span.SetAttributes(attribute.Bool("db.cached", true))
			return cached, nil
		}
	}
	rows, err := s.queryTimed(ctx, query, args...)
	if err != nil {
		return domain.IssueCounts{}, wrapErr(err, "count issues by status")
	}
	defer rows.Close()

	counts, err := scanStatusCounts(rows)
	if err != nil {
		return domain.IssueCounts{}, err
	}
	scanErr := rows.Err()
	rows.Close() // before the plan query: see ListIssuesFiltered
	span.SetAttributes(attribute.String("db.plan", s.queryPlanText(ctx, query, args...)))
	rows.annotate(span, s.readDB())
	if scanErr == nil && versioned {
		s.statusCounts.put(key, issueCountsEntry{counts: counts, version: version, at: time.Now()})
	}
	return counts, wrapErr(scanErr, "count issues by status")
}

// scanStatusCounts adds up the grouped rows of issueStatusCountsSQL.
func scanStatusCounts(rows *timedRows) (domain.IssueCounts, error) {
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
	return counts, nil
}
