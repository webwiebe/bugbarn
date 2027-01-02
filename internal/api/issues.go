package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/mutqueue"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

const mutateTimeout = 5 * time.Second

// tryMutate races fn against a 5-second deadline.
// Returns (issue, queued=false, err) on completion, or (zero, queued=true, nil) when
// the deadline fires and the mutation was successfully queued for async application.
func tryMutate(
	ctx context.Context, q *mutqueue.Queue, rec mutqueue.Record, fn func(context.Context) (domain.Issue, error),
) (domain.Issue, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, mutateTimeout)
	defer cancel()

	type outcome struct {
		issue domain.Issue
		err   error
	}
	ch := make(chan outcome, 1)
	go func() {
		issue, err := fn(ctx)
		ch <- outcome{issue, err}
	}()

	select {
	case o := <-ch:
		return o.issue, false, o.err
	case <-ctx.Done():
		if q != nil {
			if err := q.Append(rec); err != nil {
				return domain.Issue{}, false, fmt.Errorf("mutqueue: %w", err)
			}
		}
		return domain.Issue{}, true, nil
	}
}

func (s *Server) listIssues(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	// Accept project_slug query param as a fallback for the X-BugBarn-Project header.
	// This lets the CLI and other clients filter by project without needing to set the header.
	if slug := q.Get("project_slug"); slug != "" && r.Header.Get("X-BugBarn-Project") == "" {
		proj, err := s.projects.Lookup(r.Context(), slug)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		r = r.WithContext(domain.WithProjectID(r.Context(), proj.ID))
	}

	filter, requestedLimit := buildIssueFilter(q)
	if releaseID := strings.TrimSpace(q.Get("new_in_release")); releaseID != "" {
		from, before, err := s.releases.NewIssueWindow(r.Context(), releaseID)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		filter.FirstSeenFrom, filter.FirstSeenBefore = from, before
	}
	issues, err := s.issues.ListFiltered(r.Context(), filter)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	// Ensure non-nil slice so JSON serializes as [] instead of null.
	if issues == nil {
		issues = []domain.Issue{}
	}

	hasMore := len(issues) > requestedLimit
	if hasMore {
		issues = issues[:requestedLimit]
	}
	resp := map[string]any{"issues": issues, "hasMore": hasMore}
	s.addIssueTotals(r.Context(), resp, filter, len(issues))
	// The encode span covers the JSON encoding alone (about 0.2 ms for a page of
	// 101 lean rows). Encoding straight into the ResponseWriter made the span
	// include the socket write, so a slow client read as 60 to 128 ms of encoding.
	_, span := tracing.Tracer().Start(r.Context(), "api.issues.encode",
		trace.WithAttributes(attribute.Int("count", len(issues))))
	var body bytes.Buffer
	err = json.NewEncoder(&body).Encode(resp)
	span.SetAttributes(attribute.Int("bytes", body.Len()))
	span.End()
	if err != nil {
		writeServiceError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(body.Len()))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body.Bytes())
}

// addIssueTotals adds the cached per-status counts for the request's scope and
// environment, and the total that matches the filter. A text query, a range or
// any other facet filter narrows the list in ways the counters cannot follow, so then the total is the number of
// issues in this page and totalIsApproximate is set. A failed count never fails
// the list: the page then carries no totals.
func (s *Server) addIssueTotals(ctx context.Context, resp map[string]any, filter domain.IssueFilter, loaded int) {
	environment := filter.Facets[domain.AttributeEnvironmentFacetKey]
	counts, err := s.issues.Counts(domain.WithEnvironment(ctx, environment))
	if err != nil {
		return
	}
	resp["counts"] = counts
	rangeFiltered := !filter.FirstSeenFrom.IsZero() || !filter.FirstSeenBefore.IsZero()
	otherFacets := len(filter.Facets)
	if environment != "" {
		otherFacets--
	}
	if strings.TrimSpace(filter.Query) != "" || otherFacets > 0 || rangeFiltered {
		resp["total"] = loaded
		resp["totalIsApproximate"] = true
		return
	}
	resp["total"] = counts.For(filter.Status)
	resp["totalIsApproximate"] = false
}

// buildIssueFilter parses the issue-list query params. It returns the filter
// (with Limit set to requestedLimit+1 so the caller can detect a next page) and
// the caller-requested page size.
func buildIssueFilter(q url.Values) (domain.IssueFilter, int) {
	filter := domain.IssueFilter{
		Sort:   domain.IssueSort(q.Get("sort")),
		Status: domain.IssueStatus(q.Get("status")),
		Query:  q.Get("q"),
		Lean:   true,
	}
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 500 {
			filter.Limit = n
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			filter.Offset = n
		}
	}
	if filter.Limit == 0 {
		filter.Limit = 100
	}
	requestedLimit := filter.Limit
	filter.Limit = requestedLimit + 1
	filter.Facets = parseIssueFacets(q)
	return filter, requestedLimit
}

// parseIssueFacets treats any query param that isn't a known pagination/sort key
// as a facet filter (facet_key=value).
func parseIssueFacets(q url.Values) map[string]string {
	knownParams := map[string]bool{
		"sort": true, "status": true, "q": true, "limit": true, "offset": true,
		"project_slug": true, "new_in_release": true,
	}
	var facets map[string]string
	for key, vals := range q {
		if knownParams[key] || len(vals) == 0 || strings.TrimSpace(vals[0]) == "" {
			continue
		}
		if facets == nil {
			facets = make(map[string]string)
		}
		facets[key] = vals[0]
	}
	return facets
}

func (s *Server) issueSparklines(w http.ResponseWriter, r *http.Request) {
	ids := r.URL.Query().Get("ids")
	if ids == "" {
		writeJSON(w, map[string]any{"sparklines": map[string][24]int{}})
		return
	}

	parts := strings.Split(ids, ",")
	issueIDs := make([]int64, 0, len(parts))
	displayByRowID := make(map[int64]string, len(parts))
	for _, p := range parts {
		displayID := strings.TrimSpace(p)
		if bound, confined := boundProject(r.Context()); confined {
			if issue, getErr := s.issues.Get(r.Context(), displayID); getErr != nil || issue.ProjectID != bound {
				continue
			}
		}
		rowID, err := s.issues.RowIDByDisplayID(r.Context(), displayID)
		if err != nil {
			s.logger.Warn("issues: sparkline lookup failed for display id", "display_id", displayID, "error", err)
			continue
		}
		issueIDs = append(issueIDs, rowID)
		displayByRowID[rowID] = displayID
	}

	hourlyCounts, err := s.issues.HourlyEventCounts(r.Context(), issueIDs)
	if err != nil {
		hourlyCounts = map[int64][24]int{}
	}

	result := make(map[string][24]int, len(hourlyCounts))
	for id, counts := range hourlyCounts {
		if displayID, ok := displayByRowID[id]; ok {
			result[displayID] = counts
		}
	}
	writeJSON(w, map[string]any{"sparklines": result})
}

func (s *Server) getIssue(w http.ResponseWriter, r *http.Request) {
	issueID := r.PathValue("id")
	issue, err := s.issues.Get(r.Context(), issueID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"issue": issue})
}

// mutateIssue runs one admin mutation through the durable queue and writes the
// answer: 202 with the queued marker when the store was too slow and the mutation
// was queued, the mapped service error, or the updated issue.
func (s *Server) mutateIssue(
	w http.ResponseWriter, r *http.Request, rec mutqueue.Record,
	apply func(ctx context.Context) (domain.Issue, error),
) {
	ctx := r.Context()
	// Only a project the caller named confines the lookup. Without the header the
	// context holds the default project, which says nothing about the issue (#232).
	if r.Header.Get("X-BugBarn-Project") != "" {
		if id, ok := domain.ProjectIDFromContext(ctx); ok && id > 0 {
			ctx = domain.WithIssueProject(ctx, id)
		}
	}
	issue, queued, err := tryMutate(ctx, s.mutQueue, rec, apply)
	if queued {
		writeJSONStatus(w, http.StatusAccepted, map[string]any{"queued": true, "issue_id": rec.IssueID})
		return
	}
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"issue": issue})
}

func (s *Server) resolveIssue(w http.ResponseWriter, r *http.Request) {
	issueID := r.PathValue("id")
	s.mutateIssue(w, r, mutqueue.Record{Op: mutqueue.OpResolve, IssueID: issueID},
		func(ctx context.Context) (domain.Issue, error) { return s.issues.Resolve(ctx, issueID) })
}

func (s *Server) reopenIssue(w http.ResponseWriter, r *http.Request) {
	issueID := r.PathValue("id")
	s.mutateIssue(w, r, mutqueue.Record{Op: mutqueue.OpReopen, IssueID: issueID},
		func(ctx context.Context) (domain.Issue, error) { return s.issues.Reopen(ctx, issueID) })
}

func (s *Server) muteIssue(w http.ResponseWriter, r *http.Request) {
	issueID := r.PathValue("id")
	var body struct {
		MuteMode string `json:"mute_mode"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		http.Error(w, "invalid mute payload", http.StatusBadRequest)
		return
	}
	s.mutateIssue(w, r, mutqueue.Record{Op: mutqueue.OpMute, IssueID: issueID, MuteMode: body.MuteMode},
		func(ctx context.Context) (domain.Issue, error) { return s.issues.Mute(ctx, issueID, body.MuteMode) })
}

func (s *Server) unmuteIssue(w http.ResponseWriter, r *http.Request) {
	issueID := r.PathValue("id")
	s.mutateIssue(w, r, mutqueue.Record{Op: mutqueue.OpUnmute, IssueID: issueID},
		func(ctx context.Context) (domain.Issue, error) { return s.issues.Unmute(ctx, issueID) })
}
