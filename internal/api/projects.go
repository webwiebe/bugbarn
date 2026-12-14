package api

import (
	"net/http"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	slug := projectSlug(r)
	if err := s.projects.Delete(r.Context(), slug); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) approveProject(w http.ResponseWriter, r *http.Request) {
	slug := projectSlug(r)
	if err := s.projects.Approve(r.Context(), slug); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) servePendingProjectCount(w http.ResponseWriter, r *http.Request) {
	projects, err := s.projects.List(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	projects = projectsInScope(r.Context(), projects)
	var pending []string
	for _, p := range projects {
		if p.Status == "pending" {
			pending = append(pending, p.Slug)
		}
	}
	writeJSON(w, map[string]any{"count": len(pending), "slugs": pending})
}

// projectWithUsage is one row of the project list. The three count fields are
// pointers so that "not asked for" and "asked for but unavailable" both render
// as an absent key, distinct from a real zero. They used to be plain ints
// defaulted from a discarded error, which meant a failed usage query was
// presented to the UI as "this project has no data".
type projectWithUsage struct {
	// Project carries every domain field, so a field added to domain.Project
	// reaches the API without a second edit here.
	domain.Project
	// CreatedAt shadows Project.CreatedAt to keep the list's second-resolution format.
	CreatedAt  string `json:"created_at"`
	IssueCount *int   `json:"issue_count,omitempty"`
	EventCount *int   `json:"event_count,omitempty"`
	LogCount   *int   `json:"log_count,omitempty"`

	// IssueStatus splits IssueCount into open, regressed, resolved and muted.
	IssueStatus *domain.IssueCounts `json:"issue_status,omitempty"`
}

// newProjectWithUsage is the list row of p, without usage counts.
func newProjectWithUsage(p domain.Project) projectWithUsage {
	return projectWithUsage{Project: p, CreatedAt: p.CreatedAt.Format("2006-01-02T15:04:05Z")}
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	name, slug, ok := decodeNameAndSlug(w, r, "invalid project payload")
	if !ok {
		return
	}
	p, err := s.projects.Create(r.Context(), name, slug)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSONStatus(w, http.StatusCreated, map[string]any{"project": p})
}

// updateProjectLimits handles PUT /api/v1/projects/:slug/limits — a project's
// event retention window and sampling mode.
//
// retention_days is null to inherit the deployment window and is clamped to it:
// the global sweep deletes anything past that window regardless, so accepting a
// longer value would be promising data we will not have. sampling_mode is "",
// "on" or "off"; the storage layer rejects anything else as invalid input.
func (s *Server) updateProjectLimits(w http.ResponseWriter, r *http.Request) {
	slug := projectSlug(r)

	type limitsRequest struct {
		RetentionDays *int   `json:"retention_days"`
		SamplingMode  string `json:"sampling_mode"`
	}
	req, ok := decodeBody[limitsRequest](w, r, "invalid payload")
	if !ok {
		return
	}

	clamped := false
	if req.RetentionDays != nil {
		if *req.RetentionDays < 1 {
			http.Error(w, "retention_days must be at least 1 day", http.StatusBadRequest)
			return
		}
		if max := s.globalRetentionDays; max > 0 && *req.RetentionDays > max {
			capped := max
			req.RetentionDays = &capped
			clamped = true
		}
	}

	if err := s.projects.UpdateLimits(r.Context(), slug, req.RetentionDays, strings.TrimSpace(req.SamplingMode)); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"ok":             true,
		"retention_days": req.RetentionDays,
		"sampling_mode":  req.SamplingMode,
		"clamped":        clamped,
	})
}

// updateProjectFunnelBarnURL handles PUT /api/v1/projects/:slug/funnelbarn: the
// FunnelBarn page the project's By surface rows link to. An empty funnelbarn_url
// clears it.
func (s *Server) updateProjectFunnelBarnURL(w http.ResponseWriter, r *http.Request) {
	slug := projectSlug(r)
	type funnelBarnURLRequest struct {
		FunnelBarnURL string `json:"funnelbarn_url"`
	}
	req, ok := decodeBody[funnelBarnURLRequest](w, r, "invalid payload")
	if !ok {
		return
	}
	link, err := s.projects.UpdateFunnelBarnURL(r.Context(), slug, req.FunnelBarnURL)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "funnelbarn_url": link})
}

// renameProject handles PUT /api/v1/projects/:slug
func (s *Server) renameProject(w http.ResponseWriter, r *http.Request) {
	oldSlug := projectSlug(r)
	type renameRequest struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	}
	req, ok := decodeBody[renameRequest](w, r, "invalid payload")
	if !ok {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Slug = strings.TrimSpace(req.Slug)
	if req.Name == "" || req.Slug == "" {
		http.Error(w, "name and slug are required", http.StatusBadRequest)
		return
	}
	if err := s.projects.Rename(r.Context(), oldSlug, req.Slug, req.Name); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// mergeProject handles POST /api/v1/projects/:slug/merge
func (s *Server) mergeProject(w http.ResponseWriter, r *http.Request) {
	sourceSlug := projectSlug(r)
	type mergeRequest struct {
		Target      string `json:"target"`
		Environment string `json:"environment"`
	}
	req, ok := decodeBody[mergeRequest](w, r, "invalid payload")
	if !ok {
		return
	}
	req.Target = strings.TrimSpace(req.Target)
	req.Environment = strings.TrimSpace(req.Environment)
	if req.Target == "" {
		http.Error(w, "target is required", http.StatusBadRequest)
		return
	}
	dryRun := r.URL.Query().Get("dry_run") == "true"
	rep, err := s.projects.MergeReport(r.Context(), sourceSlug, req.Target, req.Environment, dryRun)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "report": rep})
}

// --- Group endpoints ---

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.projects.ListGroups(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	// Groups span projects, so a confined key sees none of them.
	if _, confined := boundProject(r.Context()); confined {
		groups = nil
	}
	writeJSON(w, map[string]any{"groups": groups})
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	name, slug, ok := decodeNameAndSlug(w, r, "invalid payload")
	if !ok {
		return
	}
	g, err := s.projects.CreateGroup(r.Context(), name, slug)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSONStatus(w, http.StatusCreated, map[string]any{"group": g})
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) {
	slug := projectSlug(r)
	if err := s.projects.DeleteGroup(r.Context(), slug); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"deleted": true})
}

func (s *Server) assignProjectToGroup(w http.ResponseWriter, r *http.Request) {
	groupSlug := projectSlug(r)
	type groupAssignRequest struct {
		Project string `json:"project"`
	}
	req, ok := decodeBody[groupAssignRequest](w, r, "invalid payload")
	if !ok {
		return
	}
	req.Project = strings.TrimSpace(req.Project)
	if req.Project == "" {
		http.Error(w, "project is required", http.StatusBadRequest)
		return
	}
	if err := s.projects.AssignProjectToGroup(r.Context(), req.Project, groupSlug); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) removeProjectFromGroup(w http.ResponseWriter, r *http.Request) {
	if err := s.projects.RemoveProjectFromGroup(r.Context(), r.PathValue("project")); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// listGroupProjects handles GET /api/v1/groups/{slug}/projects. A group spans
// projects, so a confined caller sees only its own project among the members.
func (s *Server) listGroupProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.projects.ListGroupProjects(r.Context(), projectSlug(r))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"projects": projectsInScope(r.Context(), projects)})
}

// --- Alias endpoints ---

func (s *Server) createAlias(w http.ResponseWriter, r *http.Request) {
	type aliasRequest struct {
		Alias   string `json:"alias"`
		Project string `json:"project"`
	}
	req, ok := decodeBody[aliasRequest](w, r, "invalid payload")
	if !ok {
		return
	}
	req.Alias = strings.TrimSpace(req.Alias)
	req.Project = strings.TrimSpace(req.Project)
	if req.Alias == "" || req.Project == "" {
		http.Error(w, "alias and project are required", http.StatusBadRequest)
		return
	}
	p, err := s.projects.BySlug(r.Context(), req.Project)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if err := s.projects.CreateAlias(r.Context(), req.Alias, p.ID); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSONStatus(w, http.StatusCreated, map[string]any{"ok": true})
}

// listAliases handles GET /api/v1/aliases; a confined caller sees its own project's aliases only.
func (s *Server) listAliases(w http.ResponseWriter, r *http.Request) {
	aliases, err := s.projects.ListAliases(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if bound, confined := boundProject(r.Context()); confined {
		own := make([]domain.ProjectAlias, 0, len(aliases))
		for _, a := range aliases {
			if a.ProjectID == bound {
				own = append(own, a)
			}
		}
		aliases = own
	}
	if aliases == nil {
		aliases = []domain.ProjectAlias{}
	}
	writeJSON(w, map[string]any{"aliases": aliases})
}

func (s *Server) deleteAlias(w http.ResponseWriter, r *http.Request) {
	aliasSlug := projectSlug(r)
	if err := s.projects.DeleteAlias(r.Context(), aliasSlug); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"deleted": true})
}

// listProjects handles GET /api/v1/projects.
//
// Usage counts are opt-in via ?usage=true. Computing them aggregates three of
// the largest tables with no WHERE clause, and only the settings screen renders
// them — but every caller used to pay for them, including the project picker
// that every dashboard load blocks on. In production that made the plain list
// take upward of two seconds and time out under its own weight.
func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.projects.List(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	projects = withoutArchived(r, projectsInScope(r.Context(), projects))

	out := make([]projectWithUsage, len(projects))
	for i, p := range projects {
		out[i] = newProjectWithUsage(p)
	}

	// The defaults every project inherits unless it overrides them, so the UI can
	// render "inherit" as a real number instead of a blank.
	resp := map[string]any{
		"projects": out,
		"defaults": map[string]any{
			"retention_days": s.globalRetentionDays,
			"sample_after":   s.projects.SampleAfter(),
		},
	}
	if r.URL.Query().Get("usage") == "true" {
		s.attachUsage(r, projects, out, resp)
	}

	writeJSON(w, resp)
}

// attachUsage fills in the per-project counts, or records why it could not.
//
// A usage failure is reported, never papered over: the caller gets the project
// list it asked for with the counts absent and usage_available=false, so the UI
// can show "unavailable" instead of the zeros this endpoint used to invent when
// it discarded the error.
func (s *Server) attachUsage(r *http.Request, projects []domain.Project, out []projectWithUsage, resp map[string]any) {
	usage, stale, err := s.projects.UsageAll(r.Context())
	if err != nil {
		resp["usage_available"] = false
		return
	}
	resp["usage_available"] = true
	if stale {
		resp["usage_stale"] = true
	}
	for i, p := range projects {
		// A project with no rows in any counted table has no map entry; that is
		// a genuine zero, not missing data.
		u := usage[p.ID]
		issues, events, logs := u.IssueCount, u.EventCount, u.LogCount
		out[i].IssueCount = &issues
		out[i].EventCount = &events
		out[i].LogCount = &logs
		status := u.IssueStatus
		status.All = issues
		out[i].IssueStatus = &status
	}
}

// decodeNameAndSlug reads the {name, slug} body shared by the create-project
// and create-group endpoints, defaulting the slug from the name. It writes the
// error response and returns false when the body is unusable.
func decodeNameAndSlug(w http.ResponseWriter, r *http.Request, badBodyMsg string) (name, slug string, ok bool) {
	type nameAndSlug struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	}
	req, ok := decodeBody[nameAndSlug](w, r, badBodyMsg)
	if !ok {
		return "", "", false
	}
	name = strings.TrimSpace(req.Name)
	if name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return "", "", false
	}
	slug = req.Slug
	if slug == "" {
		slug = slugify(name)
	}
	return name, slug, true
}

func slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	var result strings.Builder
	prevDash := true // avoid leading dash
	for _, ch := range s {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') {
			result.WriteRune(ch)
			prevDash = false
		} else if !prevDash {
			result.WriteRune('-')
			prevDash = true
		}
	}
	return strings.TrimRight(result.String(), "-")
}

// projectSlug is the {slug} path wildcard of the project, group and alias routes.
func projectSlug(r *http.Request) string {
	return r.PathValue("slug")
}
