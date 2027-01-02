-- +goose Up
-- The environment an event named, so the error timeline can be narrowed to one
-- without reading event_json (#282). NULL on rows stored before this migration:
-- they count in every environment until retention removes them. '' means the
-- event named none.
ALTER TABLE events ADD COLUMN environment TEXT;

-- The same columns as idx_events_error_timeline plus environment, so the
-- filtered chart is also answered from the index alone. The unfiltered chart
-- keeps the older index, which readers on the previous version name.
CREATE INDEX IF NOT EXISTS idx_events_timeline_environment
    ON events(received_at, severity, project_id, environment, sample_weight);

-- +goose Down
DROP INDEX IF EXISTS idx_events_timeline_environment;
ALTER TABLE events DROP COLUMN environment;
