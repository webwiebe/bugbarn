package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

const (
	// logTailInterval is how often the live tail reads the store.
	logTailInterval = time.Second
	// logTailBatch caps the entries one read sends. A burst above it drops the
	// oldest of the burst, the way a slow subscriber of the old in-process hub did.
	logTailBatch = 500
)

// serveLogsStream tails the log store over SSE. It reads the rows the store
// gained since the last read, so it works in a reader as well: a reader never
// persists a log, the writer does, and both see the same database.
func (s *Server) serveLogsStream(w http.ResponseWriter, r *http.Request) {
	projectID, _ := domain.ProjectIDFromContext(r.Context())

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// The tail starts after the newest stored entry. The first read happens
	// before the headers, so a store that cannot be read answers 5xx like any
	// other read instead of opening a stream that never delivers.
	last, err := s.newestLogID(r, projectID)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ctx := r.Context()
	poll := time.NewTicker(s.logTailPeriod())
	defer poll.Stop()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ":\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-poll.C:
			fresh, err := s.logs.Query(ctx, domain.LogQuery{ProjectID: projectID, AfterID: last}, logTailBatch)
			if err != nil || len(fresh) == 0 {
				continue
			}
			last = fresh[0].ID
			if !s.sendLogEntries(w, flusher, fresh) {
				return
			}
		}
	}
}

// newestLogID is the id of the newest stored entry, 0 for an empty store.
func (s *Server) newestLogID(r *http.Request, projectID int64) (int64, error) {
	newest, err := s.logs.Query(r.Context(), domain.LogQuery{ProjectID: projectID}, 1)
	if err != nil || len(newest) == 0 {
		return 0, err
	}
	return newest[0].ID, nil
}

func (s *Server) logTailPeriod() time.Duration {
	if s.logTailEvery > 0 {
		return s.logTailEvery
	}
	return logTailInterval
}

// sendLogEntries writes entries, newest first as the store returns them, oldest
// first on the wire. It reports false once the client is gone.
func (s *Server) sendLogEntries(w http.ResponseWriter, flusher http.Flusher, entries []domain.LogEntry) bool {
	for i := len(entries) - 1; i >= 0; i-- {
		data, err := json.Marshal(entries[i])
		if err != nil {
			s.logger.Warn("logs: failed to marshal live log entry; skipping",
				"log_id", entries[i].ID, "project_id", entries[i].ProjectID, "error", err)
			continue
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return false
		}
	}
	flusher.Flush()
	return true
}
