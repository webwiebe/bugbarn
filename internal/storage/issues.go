package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

func (s *IssueStore) ListIssues(ctx context.Context) ([]domain.Issue, error) {
	return s.ListIssuesFiltered(ctx, domain.IssueFilter{})
}

func (s *IssueStore) ListIssuesFiltered(ctx context.Context, filter domain.IssueFilter) (_ []domain.Issue, retErr error) {
	ctx, span := tracing.Tracer().Start(ctx, "storage.ListIssuesFiltered")
	defer func() {
		if retErr != nil {
			span.SetStatus(codes.Error, retErr.Error())
		}
		span.End()
	}()
	orderBy := issueOrderBy(filter)

	facetFilters := collectFacetFilters(filter)

	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok {
		projectID = s.defaultProjectID
	}
	allProjects := projectID == 0

	groupIDs, hasGroupFilter := domain.ProjectIDsFromContext(ctx)

	conditions, whereArgs := issueWhereConditions(filter, projectID, allProjects, groupIDs, hasGroupFilter)

	// fromArgs holds bindings for subquery ?-placeholders in the FROM clause.
	// They must come before whereArgs in the final args slice.
	fromClause, fromArgs := buildIssueFromClause(facetFilters, projectID)
	if useOpenOrderIndex(filter, allProjects, hasGroupFilter, len(facetFilters)) {
		if name := s.openOrderIndexInUse(ctx); name != "" {
			fromClause = strings.Replace(fromClause, "issues i", "issues i INDEXED BY "+name, 1)
		}
	}

	// Combine: subquery bindings first (appear in FROM clause), then WHERE bindings.
	args := append(fromArgs, whereArgs...)

	sqlQuery := buildIssueListQuery(fromClause, conditions, orderBy, filter)

	began := time.Now()
	rows, err := s.queryTimed(ctx, sqlQuery, args...)
	if err != nil {
		return nil, wrapErr(err, "list issues")
	}
	defer rows.Close()

	issues, bytesRead, err := scanIssueRows(rows)
	// Give the connection back before the queries below (the plan, the project
	// limits): a request that holds one while it waits for a second deadlocks the
	// pool when as many requests as connections do the same.
	rows.Close()
	if err != nil {
		return nil, err
	}
	span.SetAttributes(
		attribute.Int("db.rows", len(issues)),
		attribute.Int("db.bytes_read", bytesRead),
		attribute.Int64("db.query_scan_ms", time.Since(began).Milliseconds()),
		attribute.Bool("db.lean", filter.Lean),
		attribute.String("db.query_shape", queryShape(fromClause, filter)),
		attribute.String("db.plan", s.queryPlanText(ctx, sqlQuery, args...)),
	)
	rows.annotate(span, s.readDB())
	s.annotateSampleRates(ctx, issues)
	return issues, nil
}

// queryShape names the plan-relevant shape of a list query for its span: whether
// the order index is named, and which sort and status filter apply. The span
// shows which variant production ran without its text.
func queryShape(fromClause string, filter domain.IssueFilter) string {
	shape := "default"
	if strings.Contains(fromClause, "INDEXED BY idx_issues_open_") {
		shape = "open_order_index"
	}
	return shape + "|status=" + filter.Status + "|sort=" + filter.Sort
}

// The open list's order index, newest first. idx_issues_open_cover (00031)
// holds every column the list reads, so 101 rows come from consecutive index
// pages. idx_issues_open_list (00030) holds only first_release and severity, and
// idx_issues_open_order (00028) neither; both stay until no pod of the previous
// release names them in INDEXED BY. A reader can run newer code than the schema
// the writer has migrated to, so the list uses the best one that exists.
const (
	openOrderIndexName       = "idx_issues_open_cover"
	listOpenOrderIndexName   = "idx_issues_open_list"
	legacyOpenOrderIndexName = "idx_issues_open_order"
)

// useOpenOrderIndex reports whether the list is the all-projects open list in
// the default order, the one shape idx_issues_open_order serves. The planner
// does not pick that index on its own without table statistics, so the query
// names it.
func useOpenOrderIndex(filter domain.IssueFilter, allProjects, hasGroupFilter bool, facetFilters int) bool {
	if filter.Status != "open" || !allProjects || hasGroupFilter || facetFilters > 0 {
		return false
	}
	return filter.Sort != "first_seen" && filter.Sort != "event_count"
}

// openOrderIndexInUse names the best order index the schema has, or "" when
// none exists. Naming a missing index is a query error, so the answer is
// checked until the current index is seen.
func (s *core) openOrderIndexInUse(ctx context.Context) string {
	if s.openOrderIndex.Load() {
		return openOrderIndexName
	}
	rows, err := s.readDB().QueryContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'index' AND name IN (?, ?, ?)`,
		openOrderIndexName, listOpenOrderIndexName, legacyOpenOrderIndexName)
	if err != nil {
		return ""
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			have[name] = true
		}
	}
	for _, name := range []string{openOrderIndexName, listOpenOrderIndexName, legacyOpenOrderIndexName} {
		if have[name] {
			if name == openOrderIndexName {
				s.openOrderIndex.Store(true)
			}
			return name
		}
	}
	return ""
}

// annotateSampleRates fills in each issue's SampleRate, so the UI can say "1 in
// 100" without knowing anything about the ladder or which projects opted out.
//
// The threshold lookup is cached per project, and an issue list is almost always
// one project, so this is a map hit per row rather than a query per row.
func (s *core) annotateSampleRates(ctx context.Context, issues []domain.Issue) {
	s.preloadLimits(ctx, issues)
	thresholds := make(map[int64]int64)
	for i := range issues {
		projectID := issues[i].ProjectID
		threshold, ok := thresholds[projectID]
		if !ok {
			threshold = s.sampleAfterFor(ctx, projectID)
			thresholds[projectID] = threshold
		}
		issues[i].SampleRate = int(sampleRateFor(int64(issues[i].EventCount), threshold))
	}
}

// buildIssueListQuery assembles the SELECT/FROM/WHERE/ORDER BY/LIMIT SQL for the
// issue list query from the already-built FROM clause, WHERE conditions, and
// ORDER BY expression.
func buildIssueListQuery(fromClause string, conditions []string, orderBy string, filter domain.IssueFilter) string {
	material, explanation, representative := "i.fingerprint_material", "i.fingerprint_explanation_json", "i.representative_event_json"
	if filter.Lean {
		material, explanation, representative = leanIssueColumns()
	}
	sqlQuery := `
SELECT
	i.id,
	i.fingerprint,
	` + material + `,
	` + explanation + `,
	i.title,
	i.normalized_title,
	i.exception_type,
	i.status,
	i.mute_mode,
	i.resolved_at,
	i.reopened_at,
	i.last_regressed_at,
	i.regression_count,
	i.first_seen,
	i.last_seen,
	i.event_count,
	` + representative + `,
	COALESCE(p.slug, '') AS project_slug,
	i.issue_number,
	COALESCE(p.issue_prefix, '') AS issue_prefix,
	i.project_id,
	i.first_release
FROM ` + fromClause
	if len(conditions) > 0 {
		sqlQuery += `
WHERE ` + strings.Join(conditions, " AND ")
	}
	sqlQuery += `
ORDER BY ` + orderBy

	if filter.Limit > 0 {
		sqlQuery += fmt.Sprintf(" LIMIT %d", filter.Limit)
		if filter.Offset > 0 {
			sqlQuery += fmt.Sprintf(" OFFSET %d", filter.Offset)
		}
	}
	return sqlQuery
}

// scanIssueRows materializes all rows from an issue list query into a slice.
// It also returns the bytes of the wide columns it read, for the list span.
func scanIssueRows(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}) ([]domain.Issue, int, error) {
	issues := []domain.Issue{}
	var bytesRead int
	for rows.Next() {
		issue, n, err := scanIssueSized(rows)
		if err != nil {
			return nil, 0, wrapErr(err, "scan issue")
		}
		bytesRead += n
		issues = append(issues, issue)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, wrapErr(err, "list issues")
	}
	return issues, bytesRead, nil
}

// leanIssueColumns are the three wide columns of the list query in their lean
// form. The representative event is a full event, many kilobytes on overflow
// pages, and the list reads one word from it, so the stored severity stands in.
// COALESCE evaluates its arguments in order and stops at the first value, so
// the event is only read for a row whose severity the backfill has not set.
func leanIssueColumns() (material, explanation, representative string) {
	return "''", "'[]'",
		"json_object('severity', COALESCE(i.severity, json_extract(i.representative_event_json, '$.severity'), ''))"
}

// facetFilter is a single non-empty facet key/value constraint.
type facetFilter struct{ k, v string }

// collectFacetFilters returns the filter's non-empty facet key/value pairs.
func collectFacetFilters(filter domain.IssueFilter) []facetFilter {
	var facetFilters []facetFilter
	for fk, fv := range filter.Facets {
		if strings.TrimSpace(fk) != "" && strings.TrimSpace(fv) != "" {
			facetFilters = append(facetFilters, facetFilter{fk, fv})
		}
	}
	return facetFilters
}

// buildIssueFromClause builds the FROM clause (and its subquery bind args) for
// the issue list query. When facet filters are present it joins an INTERSECT
// subquery that enforces AND semantics across all filters.
func buildIssueFromClause(facetFilters []facetFilter, projectID int64) (string, []any) {
	if len(facetFilters) == 0 {
		return "issues i LEFT JOIN projects p ON p.id = i.project_id", nil
	}
	// Build an INTERSECT subquery: one branch per facet filter that returns
	// matching issue_ids. The join enforces AND semantics across all filters.
	// Always project-scoped — facet filtering across all projects is intentionally
	// unsupported (no backing index, no caller needs it). With projectID==0 the
	// subquery matches nothing rather than full-scanning every project's facets.
	var fromArgs []any
	var subqueries []string
	for _, f := range facetFilters {
		subqueries = append(subqueries,
			`SELECT issue_id FROM issue_facets WHERE project_id = ? AND facet_key = ? AND facet_value = ?`)
		fromArgs = append(fromArgs, projectID, f.k, f.v)
	}
	fromClause := fmt.Sprintf(`issues i INNER JOIN (%s) ef ON i.id = ef.issue_id LEFT JOIN projects p ON p.id = i.project_id`,
		strings.Join(subqueries, " INTERSECT "))
	return fromClause, fromArgs
}

// issueOrderBy maps the filter's sort/status to the ORDER BY clause.
func issueOrderBy(filter domain.IssueFilter) string {
	var orderBy string
	switch filter.Sort {
	case "first_seen":
		orderBy = "i.first_seen DESC, i.id DESC"
	case "event_count":
		orderBy = "i.event_count DESC, i.id DESC"
	default:
		orderBy = "i.last_seen DESC, i.id DESC"
	}
	if filter.Status == "open" {
		orderBy = "(CASE WHEN i.status = 'regressed' THEN 0 ELSE 1 END), " + orderBy
	}
	return orderBy
}

// issueWhereConditions builds the WHERE conditions and their bound args from the
// project/group scope and the filter's status/query.
func issueWhereConditions(
	filter domain.IssueFilter, projectID int64, allProjects bool, groupIDs []int64, hasGroupFilter bool,
) (conditions []string, whereArgs []any) {
	if hasGroupFilter {
		placeholders := make([]string, len(groupIDs))
		for i, id := range groupIDs {
			placeholders[i] = "?"
			whereArgs = append(whereArgs, id)
		}
		conditions = append(conditions, "i.project_id IN ("+strings.Join(placeholders, ",")+")")
	} else if !allProjects {
		conditions = append(conditions, "i.project_id = ?")
		whereArgs = append(whereArgs, projectID)
	}

	switch filter.Status {
	case "open":
		conditions = append(conditions, "i.status IN ('unresolved', 'regressed')")
	case "regressed":
		// Open issues that came back after a resolve or an until-regression mute.
		conditions = append(conditions, "i.status IN ('unresolved', 'regressed') AND i.regression_count > 0")
	case "muted":
		conditions = append(conditions, "i.status = 'muted'")
	case "resolved":
		conditions = append(conditions, "i.status = 'resolved'")
		// "all" or "" → no status filter
	}

	if q := strings.TrimSpace(filter.Query); q != "" {
		conditions = append(conditions, "(i.title LIKE ? OR i.normalized_title LIKE ?)")
		like := "%" + q + "%"
		whereArgs = append(whereArgs, like, like)
	}

	if !filter.FirstSeenFrom.IsZero() {
		conditions = append(conditions, "i.first_seen >= ?")
		whereArgs = append(whereArgs, formatTime(filter.FirstSeenFrom))
	}
	if !filter.FirstSeenBefore.IsZero() {
		conditions = append(conditions, "i.first_seen < ?")
		whereArgs = append(whereArgs, formatTime(filter.FirstSeenBefore))
	}

	return conditions, whereArgs
}

func (s *IssueStore) GetIssue(ctx context.Context, issueID string) (domain.Issue, error) {
	ctx, span := tracing.Tracer().Start(ctx, "storage.GetIssue")
	defer span.End()
	span.SetAttributes(attribute.String("issue_id", issueID))
	rowID, err := s.IssueRowIDByDisplayID(ctx, issueID)
	if err != nil {
		return domain.Issue{}, err
	}
	return s.issueByRowID(ctx, rowID)
}

// IssueByFingerprint loads the issue of a project that carries fingerprint.
func (s *IssueStore) IssueByFingerprint(ctx context.Context, projectID int64, fingerprint string) (domain.Issue, error) {
	var rowID int64
	err := s.readDB().QueryRowContext(ctx,
		`SELECT id FROM issues WHERE project_id = ? AND fingerprint = ?`, projectID, fingerprint).Scan(&rowID)
	if err != nil {
		return domain.Issue{}, wrapNotFound(err, "issue not found")
	}
	return s.issueByRowID(ctx, rowID)
}

func (s *IssueStore) issueByRowID(ctx context.Context, rowID int64) (domain.Issue, error) {
	const sel = `
SELECT
	i.id,
	i.fingerprint,
	i.fingerprint_material,
	i.fingerprint_explanation_json,
	i.title,
	i.normalized_title,
	i.exception_type,
	i.status,
	i.mute_mode,
	i.resolved_at,
	i.reopened_at,
	i.last_regressed_at,
	i.regression_count,
	i.first_seen,
	i.last_seen,
	i.event_count,
	i.representative_event_json,
	COALESCE(p.slug, '') AS project_slug,
	i.issue_number,
	COALESCE(p.issue_prefix, '') AS issue_prefix,
	i.project_id,
	i.first_release
FROM issues i
LEFT JOIN projects p ON p.id = i.project_id
WHERE i.id = ?`

	row := s.readDB().QueryRowContext(ctx, sel, rowID)
	issue, err := scanIssue(row)
	if err != nil {
		return domain.Issue{}, wrapNotFound(err, "issue not found")
	}
	issue.SampleRate = int(sampleRateFor(int64(issue.EventCount), s.sampleAfterFor(ctx, issue.ProjectID)))
	return issue, nil
}

// parseIssueTimes fills the issue's time fields from their stored text. First
// and last seen are required; the resolved, reopened and regressed times are
// empty on an issue that never had them, so a parse failure leaves them zero.
func parseIssueTimes(issue *domain.Issue, firstSeen, lastSeen, resolvedAt, reopenedAt, lastRegressedAt string) error {
	parsedFirstSeen, err := parseTime(firstSeen)
	if err != nil {
		return err
	}
	parsedLastSeen, err := parseTime(lastSeen)
	if err != nil {
		return err
	}
	issue.FirstSeen = parsedFirstSeen
	issue.LastSeen = parsedLastSeen
	issue.ResolvedAt, _ = parseTime(resolvedAt)
	issue.ReopenedAt, _ = parseTime(reopenedAt)
	issue.LastRegressedAt, _ = parseTime(lastRegressedAt)
	return nil
}

func scanIssue(scanner interface {
	Scan(dest ...any) error
}) (domain.Issue, error) {
	issue, _, err := scanIssueSized(scanner)
	return issue, err
}

// scanIssueSized is scanIssue that also reports the bytes of the wide columns
// (fingerprint material, explanation and representative event) it read.
func scanIssueSized(scanner interface {
	Scan(dest ...any) error
}) (domain.Issue, int, error) {
	var (
		id                int64
		issue             domain.Issue
		representativeRaw []byte
		explanationRaw    []byte
		firstSeen         string
		lastSeen          string
		resolvedAt        string
		reopenedAt        string
		lastRegressedAt   string
		issueNumber       int
		issuePrefix       string
	)
	if err := scanner.Scan(
		&id,
		&issue.Fingerprint,
		&issue.FingerprintMaterial,
		&explanationRaw,
		&issue.Title,
		&issue.NormalizedTitle,
		&issue.ExceptionType,
		&issue.Status,
		&issue.MuteMode,
		&resolvedAt,
		&reopenedAt,
		&lastRegressedAt,
		&issue.RegressionCount,
		&firstSeen,
		&lastSeen,
		&issue.EventCount,
		&representativeRaw,
		&issue.ProjectSlug,
		&issueNumber,
		&issuePrefix,
		&issue.ProjectID,
		&issue.FirstRelease,
	); err != nil {
		return domain.Issue{}, 0, err
	}
	if err := unmarshalStringSlice(explanationRaw, &issue.FingerprintExplanation); err != nil {
		return domain.Issue{}, 0, err
	}
	if err := json.Unmarshal(representativeRaw, &issue.RepresentativeEvent); err != nil {
		return domain.Issue{}, 0, err
	}
	if err := parseIssueTimes(&issue, firstSeen, lastSeen, resolvedAt, reopenedAt, lastRegressedAt); err != nil {
		return domain.Issue{}, 0, err
	}
	issue.IssueNumber = issueNumber
	issue.ID = displayIssueID(issuePrefix, issueNumber, id)
	return issue, len(representativeRaw) + len(explanationRaw) + len(issue.FingerprintMaterial), nil
}
