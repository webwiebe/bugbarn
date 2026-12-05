package storage

import (
	"context"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// RecordMail stores one sent or held-back mail.
func (s *SettingsStore) RecordMail(ctx context.Context, m domain.MailRecord) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO mail_log (at, path, outcome, severity, project, title, url)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		formatTime(m.At), string(m.Path), string(m.Outcome), m.Severity, m.Project, m.Title, m.URL)
	return wrapErr(err, "record mail")
}

// SentMailSince counts the mails sent from since on, by path.
func (s *SettingsStore) SentMailSince(ctx context.Context, since time.Time) (map[domain.MailPath]int, error) {
	rows, err := s.readDB().QueryContext(ctx,
		`SELECT path, COUNT(*) FROM mail_log WHERE at >= ? AND outcome = ? GROUP BY path`,
		formatTime(since), string(domain.MailSent))
	if err != nil {
		return nil, wrapErr(err, "count sent mail")
	}
	defer func() { _ = rows.Close() }()

	out := map[domain.MailPath]int{}
	for rows.Next() {
		var path string
		var n int
		if err := rows.Scan(&path, &n); err != nil {
			return nil, wrapErr(err, "count sent mail")
		}
		out[domain.MailPath(path)] = n
	}
	return out, wrapErr(rows.Err(), "count sent mail")
}

// UnreportedMail returns up to limit held-back mails no summary has listed yet,
// oldest first, with their total and the highest id among all of them.
func (s *SettingsStore) UnreportedMail(ctx context.Context, limit int) ([]domain.MailRecord, int, int64, error) {
	const where = ` FROM mail_log WHERE reported_at IS NULL AND outcome <> 'sent'`
	var total int
	var maxID int64
	if err := s.readDB().QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(MAX(id), 0)`+where).Scan(&total, &maxID); err != nil {
		return nil, 0, 0, wrapErr(err, "count unreported mail")
	}
	rows, err := s.readDB().QueryContext(ctx,
		`SELECT id, at, path, outcome, severity, project, title, url`+where+` AND id <= ? ORDER BY id LIMIT ?`,
		maxID, limit)
	if err != nil {
		return nil, 0, 0, wrapErr(err, "list unreported mail")
	}
	defer func() { _ = rows.Close() }()

	var out []domain.MailRecord
	for rows.Next() {
		var m domain.MailRecord
		var at, path, outcome string
		if err := rows.Scan(&m.ID, &at, &path, &outcome, &m.Severity, &m.Project, &m.Title, &m.URL); err != nil {
			return nil, 0, 0, wrapErr(err, "list unreported mail")
		}
		m.At, m.Path, m.Outcome = parseTimeOrZero(at), domain.MailPath(path), domain.MailOutcome(outcome)
		out = append(out, m)
	}
	return out, total, maxID, wrapErr(rows.Err(), "list unreported mail")
}

// MarkMailReported marks the held-back mails up to maxID as listed in a summary.
func (s *SettingsStore) MarkMailReported(ctx context.Context, maxID int64, now time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE mail_log SET reported_at = ? WHERE reported_at IS NULL AND outcome <> 'sent' AND id <= ?`,
		formatTime(now), maxID)
	return wrapErr(err, "mark mail reported")
}

// PruneMailLog deletes mail records older than before.
func (s *SettingsStore) PruneMailLog(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM mail_log WHERE at < ?`, formatTime(before))
	return wrapErr(err, "prune mail log")
}

// SilenceAlerted returns the projects already reported as silent.
func (s *ProjectStore) SilenceAlerted(ctx context.Context) (map[int64]bool, error) {
	rows, err := s.readDB().QueryContext(ctx, `SELECT project_id FROM silence_alerts`)
	if err != nil {
		return nil, wrapErr(err, "list silence alerts")
	}
	defer func() { _ = rows.Close() }()

	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, wrapErr(err, "list silence alerts")
		}
		out[id] = true
	}
	return out, wrapErr(rows.Err(), "list silence alerts")
}

// SetSilenceAlerted records or clears that a project was reported as silent.
func (s *ProjectStore) SetSilenceAlerted(ctx context.Context, projectID int64, alerted bool) error {
	var err error
	if alerted {
		_, err = s.db.ExecContext(ctx,
			`INSERT OR IGNORE INTO silence_alerts (project_id, alerted_at) VALUES (?, ?)`,
			projectID, formatTime(time.Now()))
	} else {
		_, err = s.db.ExecContext(ctx, `DELETE FROM silence_alerts WHERE project_id = ?`, projectID)
	}
	return wrapErr(err, "set silence alert")
}
