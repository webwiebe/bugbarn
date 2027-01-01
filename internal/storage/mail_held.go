package storage

import (
	"context"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// SentIssueMailSince counts the issue mails sent from since on, by project and
// kind.
func (s *SettingsStore) SentIssueMailSince(ctx context.Context, since time.Time) (map[domain.ProjectMail]int, error) {
	rows, err := s.readDB().QueryContext(ctx,
		`SELECT project, kind, COUNT(*) FROM mail_log WHERE at >= ? AND outcome = ? AND kind <> '' GROUP BY project, kind`,
		formatTime(since), string(domain.MailSent))
	if err != nil {
		return nil, wrapErr(err, "count sent issue mail")
	}
	defer func() { _ = rows.Close() }()

	out := map[domain.ProjectMail]int{}
	for rows.Next() {
		var key domain.ProjectMail
		var n int
		if err := rows.Scan(&key.Project, &key.Kind, &n); err != nil {
			return nil, wrapErr(err, "count sent issue mail")
		}
		out[key] = n
	}
	return out, wrapErr(rows.Err(), "count sent issue mail")
}

// UnreportedHeldMail counts, per project, the mails held back between from and
// to that no summary has listed. The weekly digest is left out: it is retried.
func (s *SettingsStore) UnreportedHeldMail(ctx context.Context, from, to time.Time) (map[string]int, error) {
	rows, err := s.readDB().QueryContext(ctx, `
		SELECT project, COUNT(*) FROM mail_log
		WHERE reported_at IS NULL AND outcome <> 'sent' AND path <> ? AND at >= ? AND at < ?
		GROUP BY project`,
		string(domain.MailWeeklyDigest), formatTime(from), formatTime(to))
	if err != nil {
		return nil, wrapErr(err, "count held mail")
	}
	defer func() { _ = rows.Close() }()

	out := map[string]int{}
	for rows.Next() {
		var project string
		var n int
		if err := rows.Scan(&project, &n); err != nil {
			return nil, wrapErr(err, "count held mail")
		}
		out[project] = n
	}
	return out, wrapErr(rows.Err(), "count held mail")
}

// MarkHeldMailReported records that a summary listed the mails held back between
// from and to.
func (s *SettingsStore) MarkHeldMailReported(ctx context.Context, from, to, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE mail_log SET reported_at = ?
		WHERE reported_at IS NULL AND outcome <> 'sent' AND at >= ? AND at < ?`,
		formatTime(at), formatTime(from), formatTime(to))
	return wrapErr(err, "mark held mail reported")
}
