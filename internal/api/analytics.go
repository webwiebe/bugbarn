package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/analytics"
	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

const analyticsMaxDays = 366

func parseAnalyticsQuery(r *http.Request, projectID int64) (analytics.Query, error) {
	now := time.Now().UTC()
	end := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	start := end.AddDate(0, 0, -30)

	if s := r.URL.Query().Get("start"); s != "" {
		t, err := time.ParseInLocation("2006-01-02", s, time.UTC)
		if err != nil {
			return analytics.Query{}, fmt.Errorf("invalid start date: %w", err)
		}
		start = t
	}
	if e := r.URL.Query().Get("end"); e != "" {
		t, err := time.ParseInLocation("2006-01-02", e, time.UTC)
		if err != nil {
			return analytics.Query{}, fmt.Errorf("invalid end date: %w", err)
		}
		end = t
	}

	if start.After(end) {
		return analytics.Query{}, fmt.Errorf("start must not be after end")
	}

	if end.Sub(start) > analyticsMaxDays*24*time.Hour {
		start = end.AddDate(0, 0, -analyticsMaxDays)
	}

	environment := strings.TrimSpace(r.URL.Query().Get("environment"))
	if environment != "" && !validEnvironment(environment) {
		return analytics.Query{}, fmt.Errorf("environment must be 1 to 64 letters, digits, dots, underscores or hyphens")
	}

	return analytics.Query{
		ProjectID:   projectID,
		Start:       start,
		End:         end,
		Environment: environment,
	}, nil
}

// validEnvironment accepts 1 to 64 letters, digits, dots, underscores and hyphens.
func validEnvironment(v string) bool {
	if v == "" || len(v) > 64 {
		return false
	}
	for _, c := range v {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// resolveAnalyticsProjectID returns the project an analytics read covers. The
// request pipeline has already resolved X-BugBarn-Project into the context (an
// unknown slug answered 404, a failed lookup 503), so this never looks the slug
// up again and never falls back from a named project to the default one.
func (s *Server) resolveAnalyticsProjectID(r *http.Request) int64 {
	if id, ok := domain.ProjectIDFromContext(r.Context()); ok && id > 0 {
		return id
	}
	return s.projects.DefaultProjectID()
}

// analyticsView serves one GET /api/v1/analytics/<view> route: it parses the
// shared query once and hands it to the view's handler.
func (s *Server) analyticsView(handler func(*Server, http.ResponseWriter, *http.Request, analytics.Query)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := parseAnalyticsQuery(r, s.resolveAnalyticsProjectID(r))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		handler(s, w, r, q)
	}
}

func (s *Server) analyticsOverview(w http.ResponseWriter, r *http.Request, q analytics.Query) {
	result, err := s.analytics.QueryOverview(r.Context(), q)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, result)
}

func (s *Server) analyticsPages(w http.ResponseWriter, r *http.Request, q analytics.Query) {
	pages, err := s.analytics.QueryPages(r.Context(), q)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"pages": pages})
}

func (s *Server) analyticsTimeline(w http.ResponseWriter, r *http.Request, q analytics.Query) {
	granularity := r.URL.Query().Get("granularity")
	switch granularity {
	case "day", "week", "month":
	default:
		granularity = "day"
	}

	buckets, err := s.analytics.QueryTimeline(r.Context(), q, granularity)
	if err != nil {
		writeServiceError(w, err)
		return
	}

	writeJSON(w, map[string]any{
		"granularity": granularity,
		"buckets":     zeroFillTimeline(buckets, q.Start, q.End, granularity),
	})
}

func (s *Server) analyticsReferrers(w http.ResponseWriter, r *http.Request, q analytics.Query) {
	refs, err := s.analytics.QueryReferrers(r.Context(), q)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"referrers": refs})
}

func (s *Server) analyticsSegments(w http.ResponseWriter, r *http.Request, q analytics.Query) {
	dim := r.URL.Query().Get("dim")
	segs, err := s.analytics.QuerySegments(r.Context(), q, dim)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"dim": dim, "buckets": segs})
}

func (s *Server) analyticsFlow(w http.ResponseWriter, r *http.Request, q analytics.Query) {
	result, err := s.analytics.QueryPageFlow(r.Context(), q, r.URL.Query().Get("pathname"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, result)
}

func (s *Server) analyticsScroll(w http.ResponseWriter, r *http.Request, q analytics.Query) {
	result, err := s.analytics.QueryScrollDepth(r.Context(), q, r.URL.Query().Get("pathname"))
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, result)
}

func (s *Server) analyticsDropout(w http.ResponseWriter, r *http.Request, q analytics.Query) {
	stats, err := s.analytics.QueryDropout(r.Context(), q)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, map[string]any{"pages": stats})
}

func zeroFillTimeline(buckets []analytics.TimelineBucket, start, end time.Time, granularity string) []analytics.TimelineBucket {
	have := make(map[string]analytics.TimelineBucket, len(buckets))
	for _, b := range buckets {
		have[b.Date] = b
	}

	var keys []string
	switch granularity {
	case "week":
		// The store buckets by SQLite's %Y-W%W of each day, so a week that
		// spans New Year is two buckets. Walk the days and keep each key once.
		for cur := start.UTC(); !cur.After(end); cur = cur.AddDate(0, 0, 1) {
			if key := sqliteWeekKey(cur); len(keys) == 0 || keys[len(keys)-1] != key {
				keys = append(keys, key)
			}
		}
	case "month":
		cur := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC)
		endMonth := time.Date(end.Year(), end.Month(), 1, 0, 0, 0, 0, time.UTC)
		for !cur.After(endMonth) {
			keys = append(keys, cur.Format("2006-01"))
			cur = cur.AddDate(0, 1, 0)
		}
	default:
		cur := start
		for !cur.After(end) {
			keys = append(keys, cur.Format("2006-01-02"))
			cur = cur.AddDate(0, 0, 1)
		}
	}

	out := make([]analytics.TimelineBucket, 0, len(keys))
	for _, key := range keys {
		if b, ok := have[key]; ok {
			out = append(out, b)
		} else {
			out = append(out, analytics.TimelineBucket{Date: key})
		}
	}
	return out
}

// sqliteWeekKey formats a day the way strftime('%Y-W%W') does in the analytics
// queries: weeks start on Monday and the days before the year's first Monday
// are week 00.
func sqliteWeekKey(t time.Time) string {
	week := (t.YearDay() - 1 + 7 - (int(t.Weekday())+6)%7) / 7
	return fmt.Sprintf("%d-W%02d", t.Year(), week)
}

// pageViewProjectID resolves the project a page view belongs to from the
// X-BugBarn-Project header or the project query parameter. A request that names
// no project belongs to the default project; one that names a project the store
// cannot resolve is an error, never the default project's page view.
func (s *Server) pageViewProjectID(r *http.Request) (int64, error) {
	slug := r.Header.Get("X-BugBarn-Project")
	if slug == "" {
		slug = r.URL.Query().Get("project")
	}
	if slug != "" {
		proj, err := s.projects.Ensure(r.Context(), slug)
		if err != nil {
			return 0, err
		}
		return proj.ID, nil
	}
	return s.projects.DefaultProjectID(), nil
}

// splitReferrer returns the host and path of a referrer URL, or empty strings
// when it is blank or does not parse.
func splitReferrer(referrer string) (host, path string) {
	if referrer == "" {
		return "", ""
	}
	u, err := url.Parse(referrer)
	if err != nil {
		return "", ""
	}
	return u.Host, u.Path
}

// capPageViewProps keeps at most 10 props and cuts each value to 200 bytes.
func capPageViewProps(in map[string]string) map[string]string {
	props := make(map[string]string, len(in))
	count := 0
	for k, v := range in {
		if count >= 10 {
			break
		}
		if len(v) > 200 {
			v = v[:200]
		}
		props[k] = v
		count++
	}
	return props
}

// setPageViewEnvironment puts the environment in props, where the environment
// filter reads it, so the page-view table needs no new column. It runs after the
// props cap so the environment can never be the prop that is cut. An invalid
// value is dropped.
func setPageViewEnvironment(props map[string]string, field string) {
	if env := strings.TrimSpace(field); validEnvironment(env) {
		props["environment"] = env
	} else if !validEnvironment(props["environment"]) {
		delete(props, "environment")
	}
}

// pageViewPayload is the body of a page view collect call.
type pageViewPayload struct {
	Pathname         string            `json:"pathname"`
	Hostname         string            `json:"hostname"`
	Referrer         string            `json:"referrer"`
	VisitorID        string            `json:"visitorId"`
	SessionID        string            `json:"sessionId"`
	ScreenWidth      int               `json:"screenWidth"`
	Duration         int64             `json:"duration"`
	MaxScrollPct     int               `json:"maxScrollPct"`
	InteractionCount int               `json:"interactionCount"`
	ExitPathname     string            `json:"exitPathname"`
	Props            map[string]string `json:"props"`
	Environment      string            `json:"environment"`
}

func (s *Server) collectPageView(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}

	var payload pageViewPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	if strings.TrimSpace(payload.Pathname) == "" {
		http.Error(w, "pathname is required", http.StatusBadRequest)
		return
	}

	ctx := r.Context()
	projectID, err := s.pageViewProjectID(r)
	if err != nil {
		if errors.Is(err, apperr.ErrInvalidInput) {
			writeServiceError(w, err)
			return
		}
		// A lookup that failed is the store's trouble; the page view is retryable.
		w.Header().Set("Retry-After", "1")
		http.Error(w, "project lookup unavailable", http.StatusServiceUnavailable)
		return
	}
	referrerHost, referrerPath := splitReferrer(payload.Referrer)
	props := capPageViewProps(payload.Props)
	setPageViewEnvironment(props, payload.Environment)

	pv := analytics.PageView{
		ProjectID:        projectID,
		Ts:               time.Now().UTC(),
		Pathname:         payload.Pathname,
		Hostname:         payload.Hostname,
		ReferrerHost:     referrerHost,
		ReferrerPath:     referrerPath,
		VisitorID:        payload.VisitorID,
		SessionID:        payload.SessionID,
		DurationMs:       payload.Duration,
		ScreenWidth:      payload.ScreenWidth,
		MaxScrollPct:     payload.MaxScrollPct,
		InteractionCount: payload.InteractionCount,
		ExitPathname:     payload.ExitPathname,
		Props:            props,
	}

	if err := s.analytics.InsertPageView(ctx, pv); err != nil {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}

	writeJSONStatus(w, http.StatusAccepted, map[string]any{})
}

func (s *Server) serveAnalyticsSnippet(w http.ResponseWriter, r *http.Request) {
	origin := s.publicURL
	if origin == "" {
		scheme := "https"
		if r.TLS == nil && r.Header.Get("X-Forwarded-Proto") == "" {
			scheme = "http"
		}
		origin = scheme + "://" + r.Host
	}

	project := r.URL.Query().Get("project")

	snippet := `(function(){
  var E="__ENDPOINT__",P="__PROJECT__";
  var vid=localStorage.getItem('_bb_vid');
  if(!vid){
    vid=(crypto.randomUUID?crypto.randomUUID():Math.random().toString(36).slice(2)+Date.now().toString(36));
    localStorage.setItem('_bb_vid',vid);
  }
  var sid=sessionStorage.getItem('_bb_sid');
  if(!sid){
    sid=(crypto.randomUUID?crypto.randomUUID():Math.random().toString(36).slice(2)+Date.now().toString(36));
    sessionStorage.setItem('_bb_sid',sid);
  }
  var t0=Date.now(),scroll=0,clicks=0,exitPath='';
  window.addEventListener('scroll',function(){
    var s=Math.round(window.scrollY/(document.documentElement.scrollHeight-window.innerHeight||1)*100);
    if(s>scroll)scroll=s<100?s:100;
  },{passive:true});
  document.addEventListener('click',function(e){
    clicks++;var a=e.target.closest('a');
    if(a&&a.hostname===location.hostname)exitPath=a.pathname;
  });
  document.addEventListener('keydown',function(){clicks++;});
  function send(dur){
    var payload=JSON.stringify({
      pathname:location.pathname,hostname:location.hostname,referrer:document.referrer||'',
      visitorId:vid,sessionId:sid,screenWidth:screen.width,duration:dur,
      maxScrollPct:scroll,interactionCount:clicks,exitPathname:exitPath,
      props:(window.__bb_analytics&&window.__bb_analytics.props)||{}
    });
    navigator.sendBeacon?
      navigator.sendBeacon(E+'/api/v1/analytics/collect?project='+P,payload):
      fetch(E+'/api/v1/analytics/collect?project='+P,{method:'POST',body:payload,keepalive:true});
  }
  document.readyState==='loading'?document.addEventListener('DOMContentLoaded',function(){send(0);}):send(0);
  document.addEventListener('visibilitychange',function(){if(document.visibilityState==='hidden')send(Date.now()-t0);});
})();`

	snippet = strings.ReplaceAll(snippet, "__ENDPOINT__", origin)
	snippet = strings.ReplaceAll(snippet, "__PROJECT__", project)

	w.Header().Set("Content-Type", "application/javascript")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write([]byte(snippet))
}
