-- +goose Up
-- scheduler_marks keeps when a writer-side schedule last ran, so a restart inside
-- the schedule's slot does not run it again (#307). One row per schedule name.
CREATE TABLE IF NOT EXISTS scheduler_marks (
    name TEXT PRIMARY KEY,
    at   TEXT NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS scheduler_marks;
