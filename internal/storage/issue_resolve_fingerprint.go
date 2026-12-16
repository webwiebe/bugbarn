package storage

import (
	"context"
	"errors"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// ResolveIssueByFingerprint closes the issue of the context's project (the
// default project without one) that carries fingerprint, the way an Alertmanager
// resolved notice does. It reports whether an issue changed: a missing issue, a
// resolved one and a muted one stay as they are, since muting is the owner's
// choice. The next event on a resolved issue reopens it as a regression.
func (s *core) ResolveIssueByFingerprint(ctx context.Context, fingerprint string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errors.New("storage is nil")
	}
	projectID, ok := domain.ProjectIDFromContext(ctx)
	if !ok {
		projectID = s.defaultProjectID
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE issues
SET status = 'resolved', mute_mode = '', resolved_at = ?, updated_at = CURRENT_TIMESTAMP
WHERE project_id = ? AND fingerprint = ? AND status NOT IN ('resolved', 'muted')`,
		formatTime(time.Now().UTC()), projectID, fingerprint)
	if err != nil {
		return false, wrapErr(err, "resolveIssueByFingerprint")
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
