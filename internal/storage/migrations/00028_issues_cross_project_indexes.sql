-- +goose Up
-- Index the cross-project issue list and its status counts.
--
-- Every issues index starts with project_id, so a request without a project
-- (GET /api/v1/issues from the dashboard's all-projects view, the CLI without
-- --project) had nothing to walk. The open list sorted every open issue in the
-- database for each request, and the grouped status count read the whole table
-- (1011 ms and 345 ms in production, p50 2.5 s for the call).
--
-- The list orders open issues regressed first, then by last_seen. The index
-- stores that order for the open statuses only, so the first page is the first
-- rows of the index. The expression must stay identical to the one in
-- issueOrderBy; TestOpenIssueListUsesOrderIndex fails when they drift.
CREATE INDEX IF NOT EXISTS idx_issues_open_order
	ON issues ((CASE WHEN status = 'regressed' THEN 0 ELSE 1 END), last_seen DESC, id DESC)
	WHERE status IN ('unresolved', 'regressed');

-- The status count without a project: status and regression_count are the whole
-- query, so it reads this narrow index and not the wide issue rows.
CREATE INDEX IF NOT EXISTS idx_issues_status_regression ON issues (status, regression_count);

-- +goose Down
DROP INDEX IF EXISTS idx_issues_status_regression;
DROP INDEX IF EXISTS idx_issues_open_order;
