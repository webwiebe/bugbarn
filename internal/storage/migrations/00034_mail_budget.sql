-- +goose Up
-- mail_log holds every mail BugBarn sent or held back: it carries the daily
-- budget over a restart and lists what the next daily summary must report.
-- reported_at is NULL on a held-back mail until a summary has listed it.
CREATE TABLE IF NOT EXISTS mail_log (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	at          TEXT NOT NULL,
	path        TEXT NOT NULL,
	outcome     TEXT NOT NULL,
	severity    TEXT NOT NULL DEFAULT '',
	project     TEXT NOT NULL DEFAULT '',
	title       TEXT NOT NULL DEFAULT '',
	url         TEXT NOT NULL DEFAULT '',
	reported_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_mail_log_at ON mail_log (at);
CREATE INDEX IF NOT EXISTS idx_mail_log_unreported
	ON mail_log (id) WHERE reported_at IS NULL AND outcome <> 'sent';

-- silence_alerts records which quiet projects have been reported, so a restart
-- does not report them again. The row goes when the project reports again.
CREATE TABLE IF NOT EXISTS silence_alerts (
	project_id INTEGER PRIMARY KEY,
	alerted_at TEXT NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS silence_alerts;
DROP TABLE IF EXISTS mail_log;
