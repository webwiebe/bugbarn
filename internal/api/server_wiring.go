package api

import (
	"github.com/wiebe-xyz/bugbarn/internal/digest"
	"github.com/wiebe-xyz/bugbarn/internal/ingesthealth"
	"github.com/wiebe-xyz/bugbarn/internal/logstream"
	"github.com/wiebe-xyz/bugbarn/internal/mutqueue"
	monitorsvc "github.com/wiebe-xyz/bugbarn/internal/service/monitors"
	projectsvc "github.com/wiebe-xyz/bugbarn/internal/service/projects"
	"github.com/wiebe-xyz/bugbarn/internal/worker"
	"github.com/wiebe-xyz/bugbarn/internal/writeforward"
)

// The setters of writePath and healthSources, and the collaborators that differ
// between the writer, the single-process monolith and a reader.

// SetMutQueue wires the mutation queue so that resolve/reopen/mute/unmute
// handlers enqueue writes instead of hitting SQLite synchronously.
func (s *Server) SetMutQueue(q *mutqueue.Queue) {
	s.mutQueue = q
}

// SetMaxSourceMapBytes sets the maximum source map upload size. Defaults to 32 MiB.
func (s *Server) SetMaxSourceMapBytes(n int64) {
	if n > 0 {
		s.maxSourceMapBytes = n
	}
}

// SetDigest wires digest configuration for the manual trigger endpoint.
func (s *Server) SetDigest(cfg digest.Config, store digest.Store) {
	s.digestConfig = &cfg
	s.digestStore = store
}

// SetLogHub wires the in-memory log streaming hub into the server.
func (s *Server) SetLogHub(h *logstream.Hub) {
	s.logHub = h
}

// SetWorkerStatus wires the background worker's health status into the server
// so the health endpoint can report worker health.
func (s *Server) SetWorkerStatus(ws *worker.Status) {
	s.workerStatus = ws
}

// SetIngestHealth wires the ingest-liveness monitor's snapshot into the health
// endpoint so a stalled write pipeline surfaces as a 503 — the signal that was
// missing during the 2026-06-21 outage. Provided as a function so the API layer
// stays decoupled from the monitor's lifecycle.
func (s *Server) SetIngestHealth(snapshot func() ingesthealth.Snapshot) {
	s.ingestHealth = snapshot
}

// SetAutoApproveProjects controls whether the setup endpoint auto-approves
// new projects instead of creating them with status=pending.
func (s *Server) SetAutoApproveProjects(auto bool) {
	s.autoApproveProjects = auto
}

// SetRetentionDays records the deployment-wide event retention window, which
// bounds what a per-project override may be set to.
func (s *Server) SetRetentionDays(days int) {
	s.globalRetentionDays = days
}

// SetWriteForwarder configures the server to forward non-GET requests to
// an upstream writer instance. Used in reader mode (CQRS split).
func (s *Server) SetWriteForwarder(f *writeforward.Proxy) {
	s.writeForwarder = f
}

// SetHeldReplayer wires the held-events replayer into the projects service so
// approving a pending project drains its backlog. Writer-only.
func (s *Server) SetHeldReplayer(r projectsvc.HeldReplayer) {
	if s.projects != nil {
		s.projects.SetHeldReplayer(r)
	}
}

// SetMonitorReporter wires the reporter that opens issues for error check-ins
// and resolves them on recovery. Writer-only: readers forward check-ins.
func (s *Server) SetMonitorReporter(r monitorsvc.Reporter) {
	if s.monitors != nil {
		s.monitors.SetReporter(r)
	}
}

// SetIngestSpool wires a spool-backed forwarder for fire-and-forget ingest
// endpoints (events, logs, analytics). When set, those endpoints append to
// the on-disk spool and return 202 instead of forwarding synchronously, so
// writer downtime during deploys does not surface as 502s to SDKs.
func (s *Server) SetIngestSpool(sp *writeforward.Spool) {
	s.ingestSpool = sp
}

// SetDBPath sets the path to the SQLite database file for the backup endpoint.
func (s *Server) SetDBPath(path string) {
	s.dbPath = path
}
