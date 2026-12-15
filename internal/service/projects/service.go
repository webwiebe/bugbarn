package projects

import (
	"context"
	"errors"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// HeldReplayer drains the held-events backlog accumulated while a project was
// pending, persisting it through the normal ingest pipeline. It is satisfied by
// *ingestproc.Replayer and wired only on the writer.
type HeldReplayer interface {
	ReplayHeld(ctx context.Context, projectID int64) (int, error)
}

type Service struct {
	projects ProjectStore
	policy   PolicyStore
	aliases  AliasStore
	groups   GroupStore
	keys     APIKeyStore
	settings SettingsStore
	logger   *slog.Logger
	// drainHeld replays the backlog of an approved project. It is never nil:
	// readers keep the no-op New installs, since they forward approvals to the
	// writer, and the writer replaces it through SetHeldReplayer.
	drainHeld func(ctx context.Context, slug string)
	usage     usageCache
}

func New(repo Repository, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		projects:  repo,
		policy:    repo,
		aliases:   repo,
		groups:    repo,
		keys:      repo,
		settings:  repo,
		logger:    logger.With("service", "projects"),
		drainHeld: func(context.Context, string) {},
	}
}

// SetHeldReplayer wires the held-events replayer used to drain a project's
// backlog on approval. Called on the writer; readers keep the no-op drain
// (they forward approvals to the writer).
func (s *Service) SetHeldReplayer(r HeldReplayer) {
	s.drainHeld = func(ctx context.Context, slug string) { s.replayHeld(ctx, r, slug) }
}

// replayHeld drains any ingest that arrived while the project was pending. The
// status is now active, so replayed records persist instead of being re-held. A
// failure is logged and not returned: the approval already succeeded, the
// backlog remains and is retried on the next approval call.
func (s *Service) replayHeld(ctx context.Context, r HeldReplayer, slug string) {
	proj, err := s.projects.ProjectBySlug(ctx, slug)
	if err != nil {
		apperr.LogFailure(ctx, s.logger, "approve: lookup project for replay", err, "slug", slug)
		return
	}
	n, err := r.ReplayHeld(ctx, proj.ID)
	if err != nil {
		apperr.LogFailure(ctx, s.logger, "approve: replay held events", err, "slug", slug, "replayed", n)
		return
	}
	if n > 0 {
		s.logger.InfoContext(ctx, "replayed held events on approval", "slug", slug, "count", n)
	}
}

func (s *Service) List(ctx context.Context) ([]domain.Project, error) {
	return traced(ctx, s, call{span: "List", msg: "list projects"},
		func(ctx context.Context) ([]domain.Project, error) { return s.projects.ListProjects(ctx) })
}

func (s *Service) Create(ctx context.Context, name, slug string) (domain.Project, error) {
	if err := rejectEnvironmentName(name, slug); err != nil {
		return domain.Project{}, err
	}
	return traced(ctx, s, call{span: "Create", msg: "create project", attrs: slugAttr(slug), args: []any{"slug", slug}},
		func(ctx context.Context) (domain.Project, error) {
			proj, err := s.projects.CreateProject(ctx, name, slug)
			if err == nil {
				s.usage.invalidate()
				s.logger.InfoContext(ctx, "project created", "slug", slug, "id", proj.ID)
			}
			return proj, err
		})
}

func (s *Service) Ensure(ctx context.Context, slug string) (domain.Project, error) {
	return traced(ctx, s, call{span: "Ensure", msg: "ensure project", attrs: slugAttr(slug)},
		func(ctx context.Context) (domain.Project, error) { return s.projects.EnsureProject(ctx, slug) })
}

func (s *Service) EnsurePending(ctx context.Context, slug string) (domain.Project, error) {
	return traced(ctx, s, call{span: "EnsurePending", msg: "ensure pending project", attrs: slugAttr(slug)},
		func(ctx context.Context) (domain.Project, error) { return s.projects.EnsureProjectPending(ctx, slug) })
}

func (s *Service) Delete(ctx context.Context, slug string) error {
	return tracedDo(ctx, s, call{span: "Delete", msg: "delete project", attrs: slugAttr(slug), args: []any{"slug", slug}},
		func(ctx context.Context) error {
			if err := s.projects.DeleteProject(ctx, slug); err != nil {
				// Treat "not found" as success: delete is idempotent.
				if errors.Is(err, apperr.ErrNotFound) {
					s.logger.InfoContext(ctx, "project already deleted", "slug", slug)
					return nil
				}
				return err
			}
			s.usage.invalidate()
			s.logger.InfoContext(ctx, "project deleted", "slug", slug)
			return nil
		})
}

func (s *Service) Approve(ctx context.Context, slug string) error {
	return tracedDo(ctx, s, call{span: "Approve", msg: "approve project", attrs: slugAttr(slug), args: []any{"slug", slug}},
		func(ctx context.Context) error {
			if err := s.projects.ApproveProject(ctx, slug); err != nil {
				return err
			}
			s.logger.InfoContext(ctx, "project approved", "slug", slug)

			// One path for writer and reader: a reader holds the no-op drain.
			s.drainHeld(ctx, slug)
			return nil
		})
}

func (s *Service) BySlug(ctx context.Context, slug string) (domain.Project, error) {
	return traced(ctx, s, call{span: "BySlug", msg: "project by slug", attrs: slugAttr(slug), args: []any{"slug", slug}},
		func(ctx context.Context) (domain.Project, error) { return s.projects.ProjectBySlug(ctx, slug) })
}

// slugAttr is the span attribute every call on one project carries.
func slugAttr(slug string) []attribute.KeyValue {
	return []attribute.KeyValue{attribute.String("slug", slug)}
}

// Lookup finds the project a slug names, following an alias, and never creates
// one. An unknown slug is apperr.ErrNotFound.
func (s *Service) Lookup(ctx context.Context, slug string) (domain.Project, error) {
	proj, err := s.BySlug(ctx, slug)
	if err == nil || !errors.Is(err, apperr.ErrNotFound) {
		return proj, err
	}
	id, err := s.ResolveAlias(ctx, slug)
	if err != nil {
		return domain.Project{}, err
	}
	all, err := s.List(ctx)
	if err != nil {
		return domain.Project{}, err
	}
	for _, p := range all {
		if p.ID == id {
			return p, nil
		}
	}
	return domain.Project{}, apperr.NotFound("project not found", nil)
}

func (s *Service) DefaultProjectID() int64 {
	return s.projects.DefaultProjectID()
}
