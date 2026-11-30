-- +goose Up
-- Give the open list of one project an index in its own order, and drop the two
-- open-list indexes the covering index (00031) replaced.
--
-- GET /api/v1/issues for one project and the open status used
-- idx_issues_project_status_regression and sorted every open issue of the
-- project in a temporary b-tree, reading each table row (547 ms for the query
-- in a production trace on 11-30, three queries 1,086 ms in all).
-- This index holds the same list columns as idx_issues_open_cover, behind
-- project_id, in the open list's order: regressed first, then last_seen and id
-- newest first.
--
-- idx_issues_open_order (00028) and idx_issues_open_list (00030) were kept for
-- pods of the previous releases that name them in INDEXED BY. Every pod runs
-- v0.236.406 or later, which names idx_issues_open_cover, and a release that
-- finds none of them leaves the hint out. Dropping two partial indexes and
-- adding one leaves one entry fewer to rewrite on every event of an issue.
CREATE INDEX IF NOT EXISTS idx_issues_project_open_cover
	ON issues (
		project_id, (CASE WHEN status = 'regressed' THEN 0 ELSE 1 END), last_seen DESC, id DESC,
		fingerprint, title, normalized_title, exception_type, status, mute_mode,
		resolved_at, reopened_at, last_regressed_at, regression_count, first_seen,
		event_count, issue_number, first_release, severity
	)
	WHERE status IN ('unresolved', 'regressed');

DROP INDEX IF EXISTS idx_issues_open_list;
DROP INDEX IF EXISTS idx_issues_open_order;

-- +goose Down
DROP INDEX IF EXISTS idx_issues_project_open_cover;
CREATE INDEX IF NOT EXISTS idx_issues_open_order
	ON issues ((CASE WHEN status = 'regressed' THEN 0 ELSE 1 END), last_seen DESC, id DESC)
	WHERE status IN ('unresolved', 'regressed');
