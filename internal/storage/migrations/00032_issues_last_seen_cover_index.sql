-- +goose Up
-- Give the list without a status filter an index in its own order.
--
-- GET /api/v1/issues with no status (or status=all) and no project reads every
-- issue, newest first. No index had that order, so the planner scanned the
-- unique (project_id, fingerprint) index, read the table row of every issue
-- (each one walks the blob's overflow chain to reach first_release and
-- severity) and sorted them in a temporary b-tree. Production traces after
-- v0.236.406 show 1.1 to 4.1 s for that plan. idx_issues_open_cover only
-- serves the open list, because it is partial.
--
-- Same list columns as idx_issues_open_cover, in last_seen order over all
-- statuses, so the first 101 rows are consecutive index pages and no table row
-- is read. The index entry moves with every event of an issue (last_seen
-- changes), like the open cover index does. The build reads every issue.
CREATE INDEX IF NOT EXISTS idx_issues_last_seen_cover
	ON issues (
		last_seen DESC, id DESC,
		project_id, fingerprint, title, normalized_title, exception_type, status, mute_mode,
		resolved_at, reopened_at, last_regressed_at, regression_count, first_seen,
		event_count, issue_number, first_release, severity
	);

-- +goose Down
DROP INDEX IF EXISTS idx_issues_last_seen_cover;
