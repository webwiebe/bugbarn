package api

import (
	"net/http"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// serveErrorTimeline answers GET /api/v1/events/timeline?range=24h|7d|30d: the
// error events per project over time, for the stacked chart on the Issues page.
// environment=<name> narrows it to one environment.
func (s *Server) serveErrorTimeline(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	ctx := domain.WithEnvironment(r.Context(), strings.TrimSpace(query.Get("environment")))
	result, err := s.timeline.ErrorTimeline(ctx, query.Get("range"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, result)
}
