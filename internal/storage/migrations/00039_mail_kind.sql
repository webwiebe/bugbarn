-- +goose Up
-- kind says whether an issue mail was about a new or a returned issue; the
-- per-project daily cap counts the two apart.
ALTER TABLE mail_log ADD COLUMN kind TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE mail_log DROP COLUMN kind;
