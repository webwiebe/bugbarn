package api

import (
	"net/http"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// deliverWrite sends an ingest write where this process keeps its writes. A
// reader with a spool forwarder appends to the spool, a reader with a writer
// forwarder relays it, and the writer or the monolith runs local.
func (s *Server) deliverWrite(w http.ResponseWriter, r *http.Request, local http.HandlerFunc) {
	if s.ingestSpool != nil {
		s.ingestSpool.Forward(w, r)
		return
	}
	s.forwardWrite(w, r, local)
}

// forwardWrite relays a write to the writer when this process is a reader, and
// runs local otherwise. Session writes use it directly because they have no spool.
func (s *Server) forwardWrite(w http.ResponseWriter, r *http.Request, local http.HandlerFunc) {
	if s.writeForwarder != nil {
		s.writeForwarder.Forward(w, r)
		return
	}
	local(w, r)
}

// handleLogsIngestPost serves a POST to the log-ingest endpoint: it checks the
// API key once (the route group set the CORS headers), forwards to the
// spool/writer when configured, and otherwise persists the batch locally under
// the key's identity.
func (s *Server) handleLogsIngestPost(w http.ResponseWriter, r *http.Request) {
	key, ok := s.ingestKey(w, r)
	if !ok {
		return
	}
	s.deliverWrite(w, r, func(w http.ResponseWriter, r *http.Request) {
		s.ingestLogsLocally(w, r, key)
	})
}

// ingestLogsLocally persists a log batch in this process: the writer, or the
// monolith. Readers never get here, deliverWrite sends their batches on. The
// batch belongs to the project the key is bound to, or to the project the
// X-BugBarn-Project header names, which the header creates when it is new.
func (s *Server) ingestLogsLocally(w http.ResponseWriter, r *http.Request, key auth.KeyIdentity) {
	projectID := key.ProjectID
	if slug := r.Header.Get("X-BugBarn-Project"); slug != "" && s.projects != nil {
		if proj, err := s.projects.Ensure(r.Context(), slug); err == nil {
			projectID = proj.ID
		}
	}
	if projectID > 0 {
		r = r.WithContext(domain.WithProjectID(r.Context(), projectID))
	}
	s.serveLogsIngest(w, r, key.Environment)
}
