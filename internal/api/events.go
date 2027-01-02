package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func (s *Server) listIssueEvents(w http.ResponseWriter, r *http.Request) {
	issueID := r.PathValue("id")

	limit := 25
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	var beforeID int64
	if v := r.URL.Query().Get("before"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			beforeID = n
		}
	}

	attrs, err := attrFilters(r.URL.Query()["attr"])
	if err != nil {
		writeServiceError(w, err)
		return
	}

	events, hasMore, err := s.issues.ListEvents(r.Context(), issueID, limit, beforeID, attrs...)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"events": events, "hasMore": hasMore})
}

// listIssueReleases answers which releases an issue occurs in, counted over the
// issue's latest events (sampled_events says how many).
func (s *Server) listIssueReleases(w http.ResponseWriter, r *http.Request) {
	issueID := r.PathValue("id")
	releases, sampled, err := s.issues.IssueReleases(r.Context(), issueID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	if releases == nil {
		releases = []domain.IssueRelease{}
	}
	writeJSON(w, map[string]any{"releases": releases, "sampled_events": sampled})
}

// defaultIssueAttributes are the keys counted when the request names none.
var defaultIssueAttributes = []string{"source", "kind"}

// listIssueAttributes answers how often each value of the attribute keys (key=,
// repeatable) occurs among the issue's stored events.
func (s *Server) listIssueAttributes(w http.ResponseWriter, r *http.Request) {
	keys := r.URL.Query()["key"]
	if len(keys) == 0 {
		keys = defaultIssueAttributes
	}
	summary, err := s.issues.IssueAttributes(r.Context(), r.PathValue("id"), keys)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, summary)
}

func (s *Server) getEvent(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	event, err := s.issues.GetEvent(r.Context(), eventID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"event": event})
}

func (s *Server) listRecentEvents(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	since := time.Now().UTC().Add(-15 * time.Minute)
	if raw := r.URL.Query().Get("since"); raw != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			since = parsed
		}
	}
	if raw := r.URL.Query().Get("window"); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil {
			since = time.Now().UTC().Add(-parsed)
		}
	}
	events, err := s.issues.ListLiveEvents(r.Context(), limit, since, environmentAttrs(r)...)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"events": events})
}

func (s *Server) streamEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ctx := r.Context()
	pollTicker := time.NewTicker(3 * time.Second)
	keepaliveTicker := time.NewTicker(15 * time.Second)
	defer pollTicker.Stop()
	defer keepaliveTicker.Stop()

	cursor := streamSince(r)
	attrs := environmentAttrs(r)

	for {
		select {
		case <-ctx.Done():
			return
		case <-keepaliveTicker.C:
			if _, err := fmt.Fprint(w, ":\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-pollTicker.C:
			// A filtered query reads event JSON. With nothing matching, the
			// cursor stays put, so keep the window it scans to the default one.
			if floor := time.Now().UTC().Add(-15 * time.Minute); len(attrs) > 0 && cursor.Before(floor) {
				cursor = floor
			}
			events, err := s.issues.ListLiveEvents(ctx, 100, cursor, attrs...)
			if err != nil {
				return
			}
			next, ok := writeLiveEvents(w, events, cursor, s.logger)
			if !ok {
				return
			}
			cursor = next
			flusher.Flush()
		}
	}
}

// environmentAttrs turns ?environment= into the attribute filter it stands for.
func environmentAttrs(r *http.Request) []domain.LogAttrFilter {
	environment := strings.TrimSpace(r.URL.Query().Get("environment"))
	if environment == "" {
		return nil
	}
	return []domain.LogAttrFilter{{Key: "environment", Value: environment}}
}

// streamSince parses the ?since query param (RFC3339 or RFC3339Nano), defaulting
// to 15 minutes ago.
func streamSince(r *http.Request) time.Time {
	since := time.Now().UTC().Add(-15 * time.Minute)
	raw := r.URL.Query().Get("since")
	if raw == "" {
		return since
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed.UTC()
	}
	if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return parsed.UTC()
	}
	return since
}

// writeLiveEvents writes each event newer than cursor as an SSE data frame
// (oldest first) and returns the advanced cursor. ok is false when writing to
// the client failed and the stream should terminate.
func writeLiveEvents(w http.ResponseWriter, events []domain.Event, cursor time.Time, logger *slog.Logger) (time.Time, bool) {
	for i := len(events) - 1; i >= 0; i-- {
		ev := events[i]
		ts := ev.ReceivedAt
		if ev.ObservedAt.After(ts) {
			ts = ev.ObservedAt
		}
		if !ts.After(cursor) {
			continue
		}
		data, err := json.Marshal(ev)
		if err != nil {
			logger.Warn("events: failed to marshal live event; skipping", "issue_id", ev.IssueID, "event_id", ev.ID, "error", err)
			continue
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return cursor, false
		}
		cursor = ts
	}
	return cursor, true
}
