package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// A project-bound API key that is not full-scope is confined to its project on
// the authenticated routes (#235): a request that names another project through
// X-BugBarn-Project or project_slug is answered 403, and an issue of another
// project is answered 404, so a leaked key reaches one project only. Full-scope
// keys, user sessions and unbound keys (including the shared static key) stay
// cross-project.

type boundProjectKey struct{}

// withBoundProject marks ctx as belonging to a caller confined to projectID.
func withBoundProject(ctx context.Context, projectID int64) context.Context {
	return context.WithValue(ctx, boundProjectKey{}, projectID)
}

// boundProject returns the project the caller is confined to, if any.
func boundProject(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(boundProjectKey{}).(int64)
	return id, ok && id > 0
}

// confinedProject returns the project an API key is confined to: its own, when
// the key is bound and not full-scope.
func confinedProject(projectID int64, scope string) (int64, bool) {
	if projectID > 0 && scope != domain.APIKeyScopeFull {
		return projectID, true
	}
	return 0, false
}

// confineBoundKey marks the request as confined when it authenticated with a
// bound, non-full-scope key and no session, and answers 403 when it names
// another project. It returns false after writing the response.
func (s *Server) confineBoundKey(
	w http.ResponseWriter, r *http.Request, usingSession, usingAPIKey bool, keyProjectID int64, scope string,
) (*http.Request, bool) {
	bound, confined := confinedProject(keyProjectID, scope)
	if !confined || !usingAPIKey || usingSession {
		return r, true
	}
	r = r.WithContext(withBoundProject(r.Context(), bound))
	return r, s.confineProjectNames(w, r)
}

var errForeignProject = errors.New("api key is bound to another project")

// projectForSlug resolves a project slug named by the request. A confined caller
// gets errForeignProject for any slug that is not its own project, and never
// creates a project; everyone else gets the usual find-or-create.
func (s *Server) projectForSlug(r *http.Request, slug string) (domain.Project, error) {
	bound, confined := boundProject(r.Context())
	if !confined {
		return s.projects.Ensure(r.Context(), slug)
	}
	proj, err := s.projects.BySlug(r.Context(), slug)
	if err != nil {
		if errors.Is(err, apperr.ErrNotFound) {
			return domain.Project{}, errForeignProject
		}
		return domain.Project{}, err
	}
	if proj.ID != bound {
		return domain.Project{}, errForeignProject
	}
	return proj, nil
}

// requireProjectInScope answers 403 when a confined caller names a project other
// than its own by path slug, and for a slug no project has, because a bound key
// neither reads nor creates another project and the answer must not tell the two
// apart. It returns false after writing the response.
func (s *Server) requireProjectInScope(w http.ResponseWriter, r *http.Request, slug string) bool {
	if _, confined := boundProject(r.Context()); !confined {
		return true
	}
	if _, err := s.projectForSlug(r, slug); err != nil {
		if errors.Is(err, errForeignProject) {
			s.logger.Warn("auth: bound key named another project", "method", r.Method, "path", r.URL.Path)
			http.Error(w, "forbidden: api key is bound to another project", http.StatusForbidden)
			return false
		}
		writeServiceError(w, err)
		return false
	}
	return true
}

// requireIssueInScope answers 404 for an issue of another project when the
// caller is confined, so the answer does not reveal that the issue exists. It
// returns false after writing the response.
func (s *Server) requireIssueInScope(w http.ResponseWriter, r *http.Request, issueID string) bool {
	bound, confined := boundProject(r.Context())
	if !confined {
		return true
	}
	issue, err := s.issues.Get(r.Context(), issueID)
	if err != nil {
		writeServiceError(w, err)
		return false
	}
	if issue.ProjectID != bound {
		http.Error(w, "not found", http.StatusNotFound)
		return false
	}
	return true
}

// inScope is the one confinement for list reads: a caller confined to a
// project keeps only the items that belong to it, every other caller gets the
// list untouched. projectOf names the project an item belongs to; an item that
// belongs to no project (0) never matches, so a confined caller sees none of it.
func inScope[T any](ctx context.Context, items []T, projectOf func(T) int64) []T {
	bound, confined := boundProject(ctx)
	if !confined {
		return items
	}
	own := make([]T, 0, 1)
	for _, item := range items {
		if projectOf(item) == bound {
			own = append(own, item)
		}
	}
	return own
}

// projectsInScope drops the projects a confined caller may not see, so a bound
// key cannot list the names and slugs of other projects.
func projectsInScope(ctx context.Context, projects []domain.Project) []domain.Project {
	return inScope(ctx, projects, func(p domain.Project) int64 { return p.ID })
}

// aliasesInScope keeps the aliases of the project a confined caller is bound to.
func aliasesInScope(ctx context.Context, aliases []domain.ProjectAlias) []domain.ProjectAlias {
	return inScope(ctx, aliases, func(a domain.ProjectAlias) int64 { return a.ProjectID })
}

// groupsInScope hides every group from a confined caller: a group spans
// projects, so none of them belongs to the caller's one.
func groupsInScope(ctx context.Context, groups []domain.ProjectGroup) []domain.ProjectGroup {
	return inScope(ctx, groups, func(domain.ProjectGroup) int64 { return 0 })
}
