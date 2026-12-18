package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/spool"
)

// refuseUnresolvedProject answers a retryable 503 for a marker whose
// X-BugBarn-Project header did not resolve to the request's project. The scope
// middleware falls back to the default project when the named project cannot be
// looked up or created, and a marker must not land there. It returns true after
// writing the response.
func (s *Server) refuseUnresolvedProject(w http.ResponseWriter, r *http.Request) bool {
	slug := r.Header.Get("X-BugBarn-Project")
	if slug == "" || s.projects == nil {
		return false
	}
	id, _ := domain.ProjectIDFromContext(r.Context())
	proj, err := s.projects.BySlug(r.Context(), slug)
	if err == nil && proj.ID == id && id > 0 {
		return false
	}
	s.logger.Warn("release: named project could not be resolved")
	w.Header().Set("Retry-After", "1")
	http.Error(w, "project lookup unavailable", http.StatusServiceUnavailable)
	return true
}

// createRelease handles POST /api/v1/releases.
func (s *Server) createRelease(w http.ResponseWriter, r *http.Request) {
	if s.refuseUnresolvedProject(w, r) {
		return
	}
	// Fire-and-forget: when an ingest spool/worker is wired, enqueue the
	// release marker and return immediately. Creating it synchronously here
	// would grab the single SQLite writer connection that the background
	// worker also holds while persisting events, so under load the create
	// blocks for many seconds and frequently times out. Auth was already
	// validated upstream in ServeHTTP. The worker creates the release within
	// one tick (~1s). When no ingest handler is configured (e.g. unit tests
	// or a writer without a worker), fall back to a synchronous create so the
	// release is immediately listable.
	if s.ingestHandler != nil {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.ingestHandler.MaxBodyBytes()))
		if err != nil {
			http.Error(w, "invalid release payload", http.StatusBadRequest)
			return
		}
		if refuseSampleRelease(w, body) {
			return
		}
		s.spoolRelease(w, r, body)
		return
	}

	var request struct {
		Name        string `json:"name"`
		Environment string `json:"environment"`
		ObservedAt  string `json:"observedAt"`
		Version     string `json:"version"`
		CommitSHA   string `json:"commitSha"`
		URL         string `json:"url"`
		Notes       string `json:"notes"`
		CreatedBy   string `json:"createdBy"`
	}
	if err := decodeJSON(w, r, &request); err != nil {
		http.Error(w, "invalid release payload", http.StatusBadRequest)
		return
	}
	if field := sampleValueField(map[string]string{"commitSha": request.CommitSHA, "url": request.URL}); field != "" {
		http.Error(w, field+" holds the example value; leave it empty or enter a real one", http.StatusBadRequest)
		return
	}
	release := domain.Release{
		Name:        request.Name,
		Environment: request.Environment,
		Version:     request.Version,
		CommitSHA:   request.CommitSHA,
		URL:         request.URL,
		Notes:       request.Notes,
		CreatedBy:   request.CreatedBy,
	}
	if parsed, err := time.Parse(time.RFC3339Nano, request.ObservedAt); err == nil {
		release.ObservedAt = parsed
	}
	item, err := s.releases.Create(r.Context(), release)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"release": item})
}

// spoolRelease queues a release marker for the worker and answers 202.
func (s *Server) spoolRelease(w http.ResponseWriter, r *http.Request, body []byte) {
	projectID, _ := domain.ProjectIDFromContext(r.Context())
	ingestID, err := s.ingestHandler.SpoolRelease(projectID, r.Header.Get("Content-Type"), r.RemoteAddr, body)
	if err != nil {
		if errors.Is(err, spool.ErrFull) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "ingest spool full", http.StatusTooManyRequests)
			return
		}
		http.Error(w, "release enqueue failed", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "ingestId": ingestID})
}

func (s *Server) listReleases(w http.ResponseWriter, r *http.Request) {
	releases, err := s.releases.List(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if env := r.URL.Query().Get("environment"); env != "" {
		kept := make([]domain.Release, 0, len(releases))
		for _, rel := range releases {
			if rel.Environment == env {
				kept = append(kept, rel)
			}
		}
		releases = kept
	}
	writeJSON(w, map[string]any{"releases": releases})
}

func (s *Server) getRelease(w http.ResponseWriter, r *http.Request) {
	item, err := s.releases.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"release": item})
}

func (s *Server) updateRelease(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Name        string `json:"name"`
		Environment string `json:"environment"`
		ObservedAt  string `json:"observedAt"`
		Version     string `json:"version"`
		CommitSHA   string `json:"commitSha"`
		URL         string `json:"url"`
		Notes       string `json:"notes"`
		CreatedBy   string `json:"createdBy"`
	}
	if err := decodeJSON(w, r, &request); err != nil {
		http.Error(w, "invalid release payload", http.StatusBadRequest)
		return
	}
	release := domain.Release{
		Name:        request.Name,
		Environment: request.Environment,
		Version:     request.Version,
		CommitSHA:   request.CommitSHA,
		URL:         request.URL,
		Notes:       request.Notes,
		CreatedBy:   request.CreatedBy,
	}
	if parsed, err := time.Parse(time.RFC3339Nano, request.ObservedAt); err == nil {
		release.ObservedAt = parsed
	}
	item, err := s.releases.Update(r.Context(), r.PathValue("id"), release)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"release": item})
}

func (s *Server) deleteRelease(w http.ResponseWriter, r *http.Request) {
	if err := s.releases.Delete(r.Context(), r.PathValue("id")); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"deleted": true})
}

// refuseSampleRelease answers 400 when a queued release body carries a form
// example value. Bodies that are not JSON objects pass through to the worker,
// which reports them as it always has.
func refuseSampleRelease(w http.ResponseWriter, body []byte) bool {
	var fields struct {
		CommitSHA string `json:"commitSha"`
		URL       string `json:"url"`
	}
	if json.Unmarshal(body, &fields) != nil {
		return false
	}
	field := sampleValueField(map[string]string{"commitSha": fields.CommitSHA, "url": fields.URL})
	if field == "" {
		return false
	}
	http.Error(w, field+" holds the example value; leave it empty or enter a real one", http.StatusBadRequest)
	return true
}
