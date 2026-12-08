-- +goose Up
-- environment binds an API key to one environment. What the key sends is stored
-- under that environment, whatever the payload names (#282). '' binds nothing.
ALTER TABLE api_keys ADD COLUMN environment TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE api_keys DROP COLUMN environment;
