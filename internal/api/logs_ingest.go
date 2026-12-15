package api

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/logparse"
)

// Bounds for the log-ingest endpoint. maxLogsBodyBytes falls back to this when
// the ingest handler (which owns the shared body cap) is not wired in.
const (
	defaultMaxLogsBodyBytes = 1 << 20 // 1 MiB
	maxLogEntries           = 10000
)

// maxLogsBodyBytes returns the request-body cap for log ingest, reusing the
// ingest handler's configured cap when available so both ingest paths agree.
func (s *Server) maxLogsBodyBytes() int64 {
	if s.ingestHandler != nil {
		if n := s.ingestHandler.MaxBodyBytes(); n > 0 {
			return n
		}
	}
	return defaultMaxLogsBodyBytes
}

func (s *Server) serveLogsIngest(w http.ResponseWriter, r *http.Request, keyEnvironment string) {
	projectID, ok := domain.ProjectIDFromContext(r.Context())
	if !ok || projectID == 0 {
		http.Error(w, "project required: provide X-BugBarn-Project header or use a project-scoped API key", http.StatusBadRequest)
		return
	}

	// Bound the request: cap total body size and the number of entries so a
	// single caller cannot force unbounded heap growth on the shared writer.
	body := http.MaxBytesReader(w, r.Body, s.maxLogsBodyBytes())

	rawEntries, ok := s.readLogEntries(w, body, r.Header.Get("Content-Type"))
	if !ok {
		return
	}

	if len(rawEntries) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	logparse.SetEnvironment(rawEntries, keyEnvironment)
	entries := make([]domain.LogEntry, 0, len(rawEntries))
	for _, obj := range rawEntries {
		entries = append(entries, logparse.ParseObject(obj, projectID))
	}

	if err := s.logs.Insert(r.Context(), entries); err != nil {
		writeServiceError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// readLogEntries parses the (already size-capped) body into raw log-entry maps
// per content type, enforcing the entry-count cap. ok is false when it has
// already written an error response.
func (s *Server) readLogEntries(w http.ResponseWriter, body io.Reader, contentType string) ([]map[string]any, bool) {
	if logparse.IsNDJSON(contentType) {
		return s.readNDJSONLogs(w, body)
	}
	return s.readJSONLogs(w, body)
}

func (s *Server) readNDJSONLogs(w http.ResponseWriter, body io.Reader) ([]map[string]any, bool) {
	var rawEntries []map[string]any
	scanner := bufio.NewScanner(body)
	// A line may be as long as the whole body; the body cap bounds it.
	scanner.Buffer(make([]byte, 0, 64<<10), int(s.maxLogsBodyBytes()))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			continue
		}
		rawEntries = append(rawEntries, obj)
		if len(rawEntries) > maxLogEntries {
			http.Error(w, "too many log entries", http.StatusRequestEntityTooLarge)
			return nil, false
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			http.Error(w, "log payload too large", http.StatusRequestEntityTooLarge)
			return nil, false
		}
		return nil, s.writeLogReadError(w, err)
	}
	return rawEntries, true
}

func (s *Server) readJSONLogs(w http.ResponseWriter, body io.Reader) ([]map[string]any, bool) {
	var payload struct {
		Logs json.RawMessage `json:"logs"`
	}
	if err := json.NewDecoder(body).Decode(&payload); err != nil {
		return nil, s.writeLogReadError(w, err)
	}
	entries, err := logparse.LogsArray(payload.Logs)
	if err != nil {
		return nil, s.writeLogReadError(w, err)
	}
	if len(entries) > maxLogEntries {
		http.Error(w, "too many log entries", http.StatusRequestEntityTooLarge)
		return nil, false
	}
	return entries, true
}

// writeLogReadError maps a body read/decode failure to 413 (over the size cap)
// or 400, and always reports false so the caller stops.
func (s *Server) writeLogReadError(w http.ResponseWriter, err error) bool {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		http.Error(w, "log payload too large", http.StatusRequestEntityTooLarge)
		return false
	}
	s.logger.Warn("logs: invalid payload", "error", err)
	msg := "invalid log payload"
	if errors.Is(err, logparse.ErrNoLogsArray) {
		msg += ": " + err.Error()
	}
	http.Error(w, msg, http.StatusBadRequest)
	return false
}
