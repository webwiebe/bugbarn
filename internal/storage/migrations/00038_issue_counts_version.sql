-- +goose Up
-- issue_counts_version moves whenever the issue status counts can change, so a
-- process can reuse counts it read before. It is bumped by triggers: the writer
-- changes issues and the readers cache the counts.
CREATE TABLE IF NOT EXISTS issue_counts_version (
    id      INTEGER PRIMARY KEY CHECK (id = 1),
    version INTEGER NOT NULL
);
INSERT OR IGNORE INTO issue_counts_version (id, version) VALUES (1, 0);

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS issue_counts_version_insert AFTER INSERT ON issues
BEGIN
    UPDATE issue_counts_version SET version = version + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS issue_counts_version_delete AFTER DELETE ON issues
BEGIN
    UPDATE issue_counts_version SET version = version + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- An event of a known issue rewrites its row without changing what is counted,
-- so the trigger compares the values.
-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS issue_counts_version_update
AFTER UPDATE OF status, regression_count, project_id ON issues
WHEN OLD.status IS NOT NEW.status
    OR OLD.regression_count IS NOT NEW.regression_count
    OR OLD.project_id IS NOT NEW.project_id
BEGIN
    UPDATE issue_counts_version SET version = version + 1 WHERE id = 1;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS issue_counts_version_update;
DROP TRIGGER IF EXISTS issue_counts_version_delete;
DROP TRIGGER IF EXISTS issue_counts_version_insert;
DROP TABLE IF EXISTS issue_counts_version;
