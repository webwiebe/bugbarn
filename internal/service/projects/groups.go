package projects

import (
	"context"

	"go.opentelemetry.io/otel/attribute"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// --- Group operations ---

func (s *Service) CreateGroup(ctx context.Context, name, slug string) (domain.ProjectGroup, error) {
	c := call{span: "CreateGroup", msg: "create group", attrs: slugAttr(slug), args: []any{"slug", slug}}
	return traced(ctx, s, c, func(ctx context.Context) (domain.ProjectGroup, error) {
		g, err := s.groups.CreateGroup(ctx, name, slug)
		if err != nil {
			return domain.ProjectGroup{}, err
		}
		s.logger.InfoContext(ctx, "group created", "slug", slug, "id", g.ID)
		return g, nil
	})
}

func (s *Service) ListGroups(ctx context.Context) ([]domain.ProjectGroup, error) {
	return traced(ctx, s, call{span: "ListGroups", msg: "list groups"},
		func(ctx context.Context) ([]domain.ProjectGroup, error) { return s.groups.ListGroups(ctx) })
}

func (s *Service) DeleteGroup(ctx context.Context, slug string) error {
	c := call{span: "DeleteGroup", msg: "delete group", attrs: slugAttr(slug), args: []any{"slug", slug}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		if err := s.groups.DeleteGroup(ctx, slug); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "group deleted", "slug", slug)
		return nil
	})
}

func (s *Service) AssignProjectToGroup(ctx context.Context, projectSlug, groupSlug string) error {
	c := call{span: "AssignProjectToGroup", msg: "assign project to group", args: []any{"project", projectSlug, "group", groupSlug},
		attrs: []attribute.KeyValue{attribute.String("project", projectSlug), attribute.String("group", groupSlug)}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		if err := s.groups.AssignProjectToGroup(ctx, projectSlug, groupSlug); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "project assigned to group", "project", projectSlug, "group", groupSlug)
		return nil
	})
}

func (s *Service) RemoveProjectFromGroup(ctx context.Context, projectSlug string) error {
	c := call{span: "RemoveProjectFromGroup", msg: "remove project from group", args: []any{"project", projectSlug},
		attrs: []attribute.KeyValue{attribute.String("project", projectSlug)}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		if err := s.groups.RemoveProjectFromGroup(ctx, projectSlug); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "project removed from group", "project", projectSlug)
		return nil
	})
}

func (s *Service) ListGroupProjects(ctx context.Context, groupSlug string) ([]domain.Project, error) {
	c := call{span: "ListGroupProjects", msg: "list group projects",
		attrs: []attribute.KeyValue{attribute.String("group", groupSlug)}}
	return traced(ctx, s, c, func(ctx context.Context) ([]domain.Project, error) {
		return s.groups.ListGroupProjects(ctx, groupSlug)
	})
}
