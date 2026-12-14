package projects

import (
	"context"
	"strconv"

	"go.opentelemetry.io/otel/attribute"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// --- Rename and Merge ---

func (s *Service) Rename(ctx context.Context, oldSlug, newSlug, newName string) error {
	c := call{span: "Rename", msg: "rename project", args: []any{"old_slug", oldSlug, "new_slug", newSlug},
		attrs: []attribute.KeyValue{attribute.String("old_slug", oldSlug), attribute.String("new_slug", newSlug)}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		if err := s.projects.RenameProject(ctx, oldSlug, newSlug, newName); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "project renamed", "old_slug", oldSlug, "new_slug", newSlug, "new_name", newName)
		return nil
	})
}

// UpdateLimits sets a project's retention window and sampling mode.
func (s *Service) UpdateLimits(ctx context.Context, slug string, retentionDays *int, sampling string) error {
	c := call{span: "UpdateLimits", msg: "update project limits", args: []any{"slug", slug},
		attrs: []attribute.KeyValue{attribute.String("slug", slug), attribute.String("sampling", sampling)}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		if err := s.policy.UpdateProjectLimits(ctx, slug, retentionDays, sampling); err != nil {
			return err
		}
		days := "inherit"
		if retentionDays != nil {
			days = strconv.Itoa(*retentionDays)
		}
		s.logger.InfoContext(ctx, "project limits updated", "slug", slug, "retention_days", days, "sampling", sampling)
		return nil
	})
}

// SampleAfter reports the deployment-wide sampling threshold, so the API can
// show what a project inheriting the default actually gets.
func (s *Service) SampleAfter() int64 { return s.policy.SampleAfter() }

func (s *Service) Merge(ctx context.Context, sourceSlug, targetSlug string) error {
	return s.MergeInto(ctx, sourceSlug, targetSlug, "")
}

// MergeInto merges the source project into the target and, when environment is
// not empty, stamps it on the source rows that name none. The name must be
// letters, digits, dots, underscores or hyphens, at most 64 bytes.
func (s *Service) MergeInto(ctx context.Context, sourceSlug, targetSlug, environment string) error {
	if !validEnvironmentName(environment) {
		return apperr.InvalidInput("environment must be 1 to 64 letters, digits, dots, underscores or hyphens", nil)
	}
	c := call{span: "Merge", msg: "merge projects", args: []any{"source", sourceSlug, "target", targetSlug},
		attrs: []attribute.KeyValue{attribute.String("source", sourceSlug), attribute.String("target", targetSlug),
			attribute.String("environment", environment)}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		var err error
		if environment == "" {
			err = s.projects.MergeProjects(ctx, sourceSlug, targetSlug)
		} else {
			err = s.projects.MergeProjectsAs(ctx, sourceSlug, targetSlug, environment)
		}
		if err != nil {
			return err
		}
		s.usage.invalidate()
		s.logger.InfoContext(ctx, "projects merged", "source", sourceSlug, "target", targetSlug, "environment", environment)
		return nil
	})
}

// MergeReport merges like MergeInto and returns what moved. With dryRun it
// changes nothing and returns what the merge would move. A source that already
// is an alias of the target returns an already-merged report, so a re-run is safe.
func (s *Service) MergeReport(ctx context.Context, sourceSlug, targetSlug, environment string,
	dryRun bool) (domain.MergeReport, error) {
	if !validEnvironmentName(environment) {
		return domain.MergeReport{}, apperr.InvalidInput("environment must be 1 to 64 letters, digits, dots, underscores or hyphens", nil)
	}
	c := call{span: "MergeReport", msg: "merge projects", args: []any{"source", sourceSlug, "target", targetSlug},
		attrs: []attribute.KeyValue{attribute.String("source", sourceSlug), attribute.String("target", targetSlug),
			attribute.String("environment", environment), attribute.Bool("dry_run", dryRun)}}
	return traced(ctx, s, c, func(ctx context.Context) (domain.MergeReport, error) {
		rep, err := s.projects.MergeProjectsReport(ctx, sourceSlug, targetSlug, environment, dryRun)
		if err != nil || dryRun || rep.AlreadyMerged {
			return rep, err
		}
		s.usage.invalidate()
		s.logger.InfoContext(ctx, "projects merged", "source", sourceSlug, "target", targetSlug, "environment", environment)
		return rep, nil
	})
}

// validEnvironmentName reports whether name is empty (no stamping) or a plain
// environment name.
func validEnvironmentName(name string) bool {
	if name == "" {
		return true
	}
	if len(name) > 64 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}
