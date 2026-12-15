package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// authenticateAndResolve enforces authentication, API-key scope, and CSRF for
// the protected endpoints, then resolves the request's project/group scope into
// its context. It returns the (possibly context-augmented) request and true to
// proceed, or false after writing an error response. Only when NO browser-auth
// mechanism is configured (neither local users nor OIDC) is it a pass-through.
func (s *Server) authenticateAndResolve(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	// All remaining endpoints require authentication. When auth is configured, the
	// request must carry either a valid session cookie or a valid API key. Full-scope
	// API keys are accepted on all protected endpoints; ingest-only keys are rejected here
	// (they may only reach the ingest endpoint handled above). The gate engages for
	// local users OR OIDC — gating on local users alone left OIDC-only deployments
	// wide open (fail-open bug).
	if !s.authEnabled() {
		return r, true
	}

	_, usingSession := s.sessionUser(r)
	apiKeyProjectID, apiKeyScope, usingAPIKey, proceed := s.authenticateAPIKey(w, r, usingSession)
	if !proceed {
		return r, false
	}

	if !usingSession && !usingAPIKey {
		s.logger.Warn("auth: rejected request", "method", r.Method, "path", r.URL.Path, "reason", "no session or API key")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return r, false
	}

	// CSRF protection: only applies to session-authenticated state-changing requests.
	// API key requests are authenticated out-of-band, so CSRF doesn't apply.
	if usingSession && !usingAPIKey && isCSRFProtected(r) {
		if !s.validCSRF(r) {
			s.logger.Warn("csrf: rejected request", "method", r.Method, "path", r.URL.Path,
				"header_present", r.Header.Get("X-BugBarn-CSRF") != "")
			http.Error(w, "invalid or missing CSRF token", http.StatusForbidden)
			return r, false
		}
	}

	s.refreshCSRFCookie(w, r, usingSession)
	s.annotateCaller(r, usingSession, usingAPIKey, apiKeyProjectID)

	r, proceed = s.confineBoundKey(w, r, usingSession, usingAPIKey, apiKeyProjectID, apiKeyScope)
	if !proceed {
		return r, false
	}

	r, proceed = s.resolveProjectScope(w, r, usingSession, usingAPIKey, apiKeyProjectID)
	return r, proceed
}

// confineProjectNames answers 403 when a confined caller names another project in
// the X-BugBarn-Project header or the project_slug query parameter. It returns
// false after writing the response.
func (s *Server) confineProjectNames(w http.ResponseWriter, r *http.Request) bool {
	for _, slug := range []string{r.Header.Get("X-BugBarn-Project"), r.URL.Query().Get("project_slug")} {
		if slug == "" {
			continue
		}
		if _, err := s.projectForSlug(r, slug); err != nil {
			if errors.Is(err, errForeignProject) {
				s.logger.Warn("auth: bound key named another project", "method", r.Method, "path", r.URL.Path)
				http.Error(w, "forbidden: api key is bound to another project", http.StatusForbidden)
				return false
			}
			w.Header().Set("Retry-After", "1")
			http.Error(w, "project lookup unavailable", http.StatusServiceUnavailable)
			return false
		}
	}
	return true
}

// authenticateAPIKey reads the request's API key. proceed is false after an
// error response was written: a key whose scope forbids the endpoint, or a key
// lookup the store failed with no session to fall back on. That failure is a
// retryable 503, not a 401 that would make the client retire a good key.
func (s *Server) authenticateAPIKey(
	w http.ResponseWriter, r *http.Request, usingSession bool,
) (projectID int64, scope string, usingKey, proceed bool) {
	if s.ingestHandler == nil {
		return 0, "", false, true
	}
	// A signed-in request without a key has no key to check, and checking
	// anyway logs it as a denied key.
	if usingSession && r.Header.Get(auth.HeaderAPIKey) == "" {
		return 0, "", false, true
	}
	pid, scope, ok, keyErr := s.ingestHandler.CheckAPIKey(r)
	if keyErr != nil && !usingSession {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "api key lookup unavailable", http.StatusServiceUnavailable)
		return 0, "", false, false
	}
	if !ok {
		return 0, "", false, true
	}
	if !s.checkAPIKeyScope(w, r, scope) {
		return 0, "", false, false
	}
	return pid, scope, true, true
}

// checkAPIKeyScope enforces the ingest-only and read-only API key restrictions
// for the current request. It returns false (after writing an error response)
// when the key's scope forbids this endpoint.
func (s *Server) checkAPIKeyScope(w http.ResponseWriter, r *http.Request, scope string) bool {
	if scope == domain.APIKeyScopeIngest {
		// Allow ingest keys to post release markers — the setup page uses
		// the same key for both events and releases — but reject every
		// other endpoint.
		if r.Pattern != "POST /api/v1/releases" {
			s.logger.Warn("auth: ingest-only key rejected", "method", r.Method, "path", r.URL.Path)
			http.Error(w, "forbidden: ingest-only key cannot access this endpoint", http.StatusForbidden)
			return false
		}
	}
	if scope == domain.APIKeyScopeRead {
		if r.Method != http.MethodGet {
			s.logger.Warn("auth: read-only key rejected non-GET", "method", r.Method, "path", r.URL.Path)
			http.Error(w, "forbidden: read-only key cannot modify data", http.StatusForbidden)
			return false
		}
		if hasRouteFlag(r, flagAdminOnly) {
			s.logger.Warn("auth: read-only key rejected settings/apikeys", "method", r.Method, "path", r.URL.Path)
			http.Error(w, "forbidden: read-only key cannot access this endpoint", http.StatusForbidden)
			return false
		}
	}
	return true
}

// refreshCSRFCookie re-issues the CSRF cookie on session-authenticated requests
// when the browser's copy is missing or stale, so the frontend always has a
// valid token available for state-changing requests.
func (s *Server) refreshCSRFCookie(w http.ResponseWriter, r *http.Request, usingSession bool) {
	if usingSession && s.sessions != nil {
		if sessionCookie, err := r.Cookie("bugbarn_session"); err == nil {
			if csrfCookie, err := r.Cookie("bugbarn_csrf"); err != nil || csrfCookie.Value != s.sessions.CSRFToken(sessionCookie.Value) {
				secure := s.secureCookie(r)
				expires := time.Now().Add(12 * time.Hour)
				http.SetCookie(w, s.sessions.CSRFCookie(sessionCookie.Value, expires, secure))
			}
		}
	}
}

// resolveProjectScope determines the request's project (or group) scope and
// returns the request augmented with the resolved IDs in its context. It returns
// false after writing the error response when the project the request names
// cannot be resolved.
func (s *Server) resolveProjectScope(
	w http.ResponseWriter, r *http.Request, usingSession, usingAPIKey bool, apiKeyProjectID int64,
) (*http.Request, bool) {
	resolvedProjectID, err := s.resolveProjectID(r, usingSession, usingAPIKey, apiKeyProjectID)
	if err != nil {
		if errors.Is(err, apperr.ErrNotFound) {
			http.Error(w, "project not found", http.StatusNotFound)
			return r, false
		}
		w.Header().Set("Retry-After", "1")
		http.Error(w, "project lookup unavailable", http.StatusServiceUnavailable)
		return r, false
	}
	r = r.WithContext(domain.WithProjectID(r.Context(), resolvedProjectID))

	// Group-scoped filtering: when a GET carries X-BugBarn-Group and no
	// specific project was selected, resolve the group to its member IDs so that
	// storage queries use IN (...) instead of showing all projects.
	// Works for both session and API key auth.
	if r.Method == http.MethodGet && resolvedProjectID == 0 {
		r = s.applyGroupScope(r)
	}

	return r, true
}

// projectRecoveryPaths answer whatever project the SPA still has selected, so a
// stale selection can be replaced from the project list.
var projectRecoveryPaths = []string{
	"/api/v1/projects", "/api/v1/groups", "/api/v1/aliases", "/api/v1/me", "/api/v1/version",
}

func isProjectRecoveryPath(path string) bool {
	for _, p := range projectRecoveryPaths {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

// headerProjectID resolves the X-BugBarn-Project slug of a request. A read
// looks the slug up (aliases included) and never creates a project; an unknown
// slug is apperr.ErrNotFound, except on the routes that restore a stale
// selection. A write finds or creates the project, so one shared key can route
// events to any project; a reader keeps the write's own resolution for the
// writer it forwards to.
func (s *Server) headerProjectID(r *http.Request, slug string) (int64, error) {
	if r.Method == http.MethodGet {
		proj, err := s.projects.Lookup(r.Context(), slug)
		if err == nil {
			return proj.ID, nil
		}
		if errors.Is(err, apperr.ErrNotFound) && isProjectRecoveryPath(r.URL.Path) {
			return 0, nil
		}
		return 0, err
	}
	proj, err := s.projects.Ensure(r.Context(), slug)
	if err != nil {
		if s.writeForwarder != nil {
			return 0, nil
		}
		return 0, err
	}
	return proj.ID, nil
}

// resolveProjectID derives the request's effective project ID from the
// X-BugBarn-Project header, the API key, or the session/default fallbacks.
func (s *Server) resolveProjectID(
	r *http.Request, usingSession, usingAPIKey bool, apiKeyProjectID int64,
) (int64, error) {
	var resolvedProjectID int64
	if slug := r.Header.Get("X-BugBarn-Project"); slug != "" {
		id, err := s.headerProjectID(r, slug)
		if err != nil {
			return 0, err
		}
		resolvedProjectID = id
	} else if usingAPIKey && apiKeyProjectID > 0 {
		resolvedProjectID = apiKeyProjectID
	} else if usingSession && r.Method != http.MethodGet {
		if !isIssueAction(r) {
			if proj, err := s.projects.BySlug(r.Context(), "default"); err == nil {
				resolvedProjectID = proj.ID
			}
		}
	}
	if resolvedProjectID == 0 && (!usingSession || r.Method != http.MethodGet) {
		resolvedProjectID = s.projects.DefaultProjectID()
	}
	return resolvedProjectID, nil
}

// applyGroupScope resolves an X-BugBarn-Group header to its member project IDs
// and stores them on the request context when the group has members.
func (s *Server) applyGroupScope(r *http.Request) *http.Request {
	if groupSlug := r.Header.Get("X-BugBarn-Group"); groupSlug != "" {
		if members, err := s.projects.ListGroupProjects(r.Context(), groupSlug); err == nil && len(members) > 0 {
			ids := make([]int64, len(members))
			for i, p := range members {
				ids[i] = p.ID
			}
			r = r.WithContext(domain.WithProjectIDs(r.Context(), ids))
		}
	}
	return r
}

// annotateCaller records who made the request on the active server span.
//
// The transport-level attributes alone cannot identify a caller: every Go
// client on the network reports the same "Go-http-client/2.0" user agent, which
// left an endpoint being polled several times a second with no way to tell
// which service was doing it. Auth has just resolved here, so this is the first
// point where the caller has a name.
func (s *Server) annotateCaller(r *http.Request, usingSession, usingAPIKey bool, apiKeyProjectID int64) {
	span := trace.SpanFromContext(r.Context())
	if !span.IsRecording() {
		return
	}

	method := "unknown"
	switch {
	case usingSession && usingAPIKey:
		method = "session+api_key"
	case usingSession:
		method = "session"
	case usingAPIKey:
		method = "api_key"
	}

	attrs := []attribute.KeyValue{
		attribute.String("bugbarn.caller.auth", method),
		attribute.String("bugbarn.caller.ip", s.clientIP(r)),
	}
	if usingAPIKey {
		// The project an API key is bound to is the closest thing to a caller
		// identity we have without logging the key itself, which must never
		// reach a span.
		attrs = append(attrs, attribute.Int64("bugbarn.caller.api_key_project_id", apiKeyProjectID))
	}
	span.SetAttributes(attrs...)
}
