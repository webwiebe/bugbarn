package ingest

import (
	"sync"
	"time"

	funnelbarn "github.com/webwiebe/funnelbarn/sdks/go"
)

// activationThrottle bounds how often the "event_ingested" product event
// fires for a given project. Ingest volume is unbounded (this is the
// error/event intake path, potentially many requests per second per
// project), so tracking every accepted request would flood FunnelBarn with
// noise disproportionate to its value.
//
// There is deliberately no per-event DB lookup here to distinguish a
// project's genuinely *first* event from a routine one: this handler only
// touches the on-disk spool by design (event persistence happens later,
// off the request path, so the single SQLite writer connection is never
// contended by ingest traffic — see cmd/bugbarn/main.go). Adding a query per
// accepted request to check "is this the first event for this project"
// would undo that separation, and a project-level "has received an event"
// flag would need a schema migration. Instead this fires a coarse "project
// is actively sending events" ping at most once per throttle window per
// project — enough for an activation/engagement signal without a migration
// or a hot-path DB read.
const activationThrottle = 5 * time.Minute

// activationTracker reports "event_ingested" to FunnelBarn, at most once per
// activationThrottle window for each project.
type activationTracker struct {
	// lastFired is the last report per project: map[int64]time.Time.
	lastFired sync.Map
	// track sends one product event; tests replace it.
	track func(event string, props map[string]any)
}

func newActivationTracker() *activationTracker {
	return &activationTracker{track: func(event string, props map[string]any) {
		funnelbarn.Track(event, props)
	}}
}

// eventIngested reports "event_ingested" for projectID at time now, at most
// once per activationThrottle window. projectID<=0 means the request used the
// global/static API key rather than a specific project, so there is no project
// to attribute the event to and it is skipped.
func (a *activationTracker) eventIngested(now time.Time, projectID int64, scope, projectSlug string) {
	if projectID <= 0 {
		return
	}
	if last, ok := a.lastFired.Load(projectID); ok {
		if now.Sub(last.(time.Time)) < activationThrottle {
			return
		}
	}
	a.lastFired.Store(projectID, now)
	a.track("event_ingested", map[string]any{
		"project_id":   projectID,
		"project_slug": projectSlug,
		"scope":        scope,
	})
}
