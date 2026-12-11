-- +goose Up
-- Carry first_release and severity in the open list's order index.
--
-- Both columns sit after representative_event_json in the issues row. That column
-- spills to overflow pages, and SQLite reads a column that lies past a spilled
-- one by walking the whole overflow chain. The list read first_release and
-- severity for 101 rows, so a cold page cache cost 400 to 470 ms of the
-- 100 to 600 ms request (SQL scan time in the production traces). With the two
-- columns in the index the list takes them from the index and never touches the
-- overflow pages; a row with no stored severity yet still reads its event.
--
-- Same order and WHERE as idx_issues_open_order (00028). That index stays: a
-- reader or writer still on the previous release names it in INDEXED BY, and
-- dropping it would fail their list until they roll. A later migration drops it.
-- The build reads first_release and severity of the open issues only.
CREATE INDEX IF NOT EXISTS idx_issues_open_list
	ON issues ((CASE WHEN status = 'regressed' THEN 0 ELSE 1 END), last_seen DESC, id DESC, first_release, severity)
	WHERE status IN ('unresolved', 'regressed');

-- +goose Down
DROP INDEX IF EXISTS idx_issues_open_list;
