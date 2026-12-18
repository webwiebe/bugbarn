-- +goose Up
-- api_key_hints keeps a short, non-secret hint of a key made from the dashboard
-- (first four and last four characters), so the keys page can tell keys apart.
-- A table of its own keeps the key check path off the new schema: a reader that
-- runs before the migration only lacks the hints.
CREATE TABLE IF NOT EXISTS api_key_hints (
    key_id INTEGER PRIMARY KEY,
    hint   TEXT NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS api_key_hints;
