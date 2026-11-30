-- +goose Up
-- Make the open list's order index cover every column the list reads.
--
-- 00030 moved first_release and severity into the index so the list stopped
-- walking the blob's overflow pages, but each of the 101 rows still read its
-- table row: one random page per row, which on a cold cache cost 330 to 560 ms
-- (the 11-30 production traces after 00030). With the list's columns in the
-- index, the same 101 rows come from a few consecutive index pages: 3 page
-- reads against 1,020 for the table (and 111 with 00030) in a test with 40 KB
-- event blobs. The one column left out is representative_event_json, which the
-- list reads only for a row with no stored severity.
--
-- Same order and WHERE as idx_issues_open_order (00028) and idx_issues_open_list
-- (00030), which stay until no pod running the previous release names them in
-- INDEXED BY; a later migration drops them. The build reads the open issues.
CREATE INDEX IF NOT EXISTS idx_issues_open_cover
	ON issues (
		(CASE WHEN status = 'regressed' THEN 0 ELSE 1 END), last_seen DESC, id DESC,
		project_id, fingerprint, title, normalized_title, exception_type, status, mute_mode,
		resolved_at, reopened_at, last_regressed_at, regression_count, first_seen,
		event_count, issue_number, first_release, severity
	)
	WHERE status IN ('unresolved', 'regressed');

-- +goose Down
DROP INDEX IF EXISTS idx_issues_open_cover;
