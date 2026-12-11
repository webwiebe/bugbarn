-- +goose Up
-- Keep the severity the issue list shows next to the row, so the list does not
-- read each issue's representative event for it.
--
-- The list needs one word from representative_event_json, a full event that is
-- many kilobytes and spills onto overflow pages. Reading 101 of them from cold
-- pages cost seconds in production. New issues write their severity on insert;
-- NULL marks a row the background backfill has not reached, and the list
-- reads the event for those rows only. ADD COLUMN rewrites nothing.
ALTER TABLE issues ADD COLUMN severity TEXT;

-- The backfill walks the rows still NULL by id. The partial index holds just
-- those rows, so it shrinks to nothing when the backfill is done.
CREATE INDEX IF NOT EXISTS idx_issues_severity_pending ON issues (id) WHERE severity IS NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_issues_severity_pending;
ALTER TABLE issues DROP COLUMN severity;
