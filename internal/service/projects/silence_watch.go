package projects

import (
	"context"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
)

// silenceWatchOff opts a project out of the silence rules. The storage layer
// checks the same value as a guard.
const silenceWatchOff = "off"

// SilenceWatch returns whether the silence rules judge a project: "" when they
// do, "off" when the project opted out.
func (s *Service) SilenceWatch(ctx context.Context, slug string) (string, error) {
	return traced(ctx, s, call{span: "SilenceWatch", msg: "read project silence watch", attrs: slugAttr(slug), args: []any{"slug", slug}},
		func(ctx context.Context) (string, error) { return s.policy.ProjectSilenceWatch(ctx, slug) })
}

// UpdateSilenceWatch sets whether the silence rules judge a project. The value
// is "" (watched) or "off" (a test project, or an app shut down on purpose).
func (s *Service) UpdateSilenceWatch(ctx context.Context, slug, raw string) (string, error) {
	c := call{span: "UpdateSilenceWatch", msg: "update project silence watch", attrs: slugAttr(slug), args: []any{"slug", slug}}
	return traced(ctx, s, c, func(ctx context.Context) (string, error) {
		value := strings.TrimSpace(raw)
		if value != "" && value != silenceWatchOff {
			return "", apperr.InvalidInput("silence_watch must be empty or \"off\"", nil)
		}
		if err := s.policy.UpdateProjectSilenceWatch(ctx, slug, value); err != nil {
			return "", err
		}
		s.logger.InfoContext(ctx, "project silence watch updated", "slug", slug, "silence_watch", value)
		return value, nil
	})
}
