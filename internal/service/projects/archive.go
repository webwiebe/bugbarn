package projects

import (
	"context"
	"time"
)

// ArchiveQuietPeriod is how long a project must have received nothing before it
// can be archived.
const ArchiveQuietPeriod = 7 * 24 * time.Hour

// Archive marks a project archived once it has been quiet for the quiet period
// and returns the time of its last event, log line or page view (zero when it
// never had one). The last activity time goes to the log, so the archive leaves
// a record of when the sender stopped. The data stays readable.
func (s *Service) Archive(ctx context.Context, slug string) (time.Time, error) {
	c := call{span: "Archive", msg: "archive project", attrs: slugAttr(slug), args: []any{"slug", slug}}
	return traced(ctx, s, c, func(ctx context.Context) (time.Time, error) {
		last, err := s.projects.ArchiveProject(ctx, slug, ArchiveQuietPeriod)
		if err == nil {
			s.logger.InfoContext(ctx, "project archived", "slug", slug, "last_event_at", formatLast(last))
		}
		return last, err
	})
}

// Unarchive returns an archived project to active.
func (s *Service) Unarchive(ctx context.Context, slug string) error {
	c := call{span: "Unarchive", msg: "unarchive project", attrs: slugAttr(slug), args: []any{"slug", slug}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		if err := s.projects.UnarchiveProject(ctx, slug); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "project unarchived", "slug", slug)
		return nil
	})
}

func formatLast(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.UTC().Format(time.RFC3339)
}
