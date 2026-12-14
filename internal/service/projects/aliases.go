package projects

import (
	"context"

	"go.opentelemetry.io/otel/attribute"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// --- Alias operations ---

func (s *Service) CreateAlias(ctx context.Context, aliasSlug string, projectID int64) error {
	c := call{span: "CreateAlias", msg: "create alias", args: []any{"alias", aliasSlug, "project_id", projectID},
		attrs: []attribute.KeyValue{attribute.String("alias", aliasSlug), attribute.Int64("project_id", projectID)}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		if err := s.aliases.CreateAlias(ctx, aliasSlug, projectID); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "alias created", "alias", aliasSlug, "project_id", projectID)
		return nil
	})
}

func (s *Service) DeleteAlias(ctx context.Context, aliasSlug string) error {
	c := call{span: "DeleteAlias", msg: "delete alias", args: []any{"alias", aliasSlug},
		attrs: []attribute.KeyValue{attribute.String("alias", aliasSlug)}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		if err := s.aliases.DeleteAlias(ctx, aliasSlug); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "alias deleted", "alias", aliasSlug)
		return nil
	})
}

func (s *Service) ResolveAlias(ctx context.Context, slug string) (int64, error) {
	return traced(ctx, s, call{span: "ResolveAlias", msg: "resolve alias", attrs: slugAttr(slug)},
		func(ctx context.Context) (int64, error) { return s.aliases.ResolveAlias(ctx, slug) })
}

func (s *Service) ListAliases(ctx context.Context) ([]domain.ProjectAlias, error) {
	return traced(ctx, s, call{span: "ListAliases", msg: "list aliases"},
		func(ctx context.Context) ([]domain.ProjectAlias, error) { return s.aliases.ListAliases(ctx) })
}
