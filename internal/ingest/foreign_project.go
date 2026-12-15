package ingest

import (
	"context"
	"net/http"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// Measurement for #235: count the requests where a project-bound key names
// another project in X-BugBarn-Project. The API layer refuses those requests
// with 403 (internal/api/keycheck.go); the counter shows how often that happens.

var foreignProjectHeaderCounter, _ = tracing.Meter().Int64Counter(
	"bugbarn.ingest.foreign_project_header",
	metric.WithDescription("Requests where a project-bound, non-full-scope API key named another project in X-BugBarn-Project."),
	metric.WithUnit("{request}"),
)

const foreignHeaderMessage = "bound api key named another project"

// SetForeignHeaderShipper sends the first sighting of each key-project and
// header-project pair to fn as well as to the log, so it outlives the pod
// (#248). fn must not block; nil turns it off.
func (h *Handler) SetForeignHeaderShipper(fn func(msg string, attrs map[string]any)) {
	h.foreignShip = fn
}

// maxForeignPairs bounds the set of logged (key project, header project) pairs,
// because the header value is client-controlled.
const maxForeignPairs = 1000

// foreignProjectObserver resolves a project ID to its slug, cached per ID.
type foreignProjectObserver struct {
	slugOf func(ctx context.Context, projectID int64) (string, error)
	slugs  sync.Map // int64 -> string

	pairsMu sync.Mutex
	pairs   map[string]struct{}
}

// SetProjectSlugResolver enables the foreign-project-header measurement. fn maps
// a project ID to its slug; without it the handler does not measure.
func (h *Handler) SetProjectSlugResolver(fn func(ctx context.Context, projectID int64) (string, error)) {
	h.foreign = &foreignProjectObserver{slugOf: fn, pairs: make(map[string]struct{})}
}

// recordSlug is the project slug a record carries: the header the caller named,
// else the project a bound key belongs to. Without either the record belongs to
// the default project. A failed lookup is an error, so the client retries and the
// event is not filed under the default project (the reader's spool does the same).
func (h *Handler) recordSlug(ctx context.Context, r *http.Request, key auth.KeyIdentity) (string, error) {
	if slug := r.Header.Get("x-bugbarn-project"); slug != "" || key.ProjectID <= 0 || h.foreign == nil {
		return slug, nil
	}
	return h.foreign.slugFor(ctx, key.ProjectID)
}

// slugFor resolves a project ID to its slug and caches the answer.
func (o *foreignProjectObserver) slugFor(ctx context.Context, projectID int64) (string, error) {
	if cached, ok := o.slugs.Load(projectID); ok {
		slug, _ := cached.(string)
		return slug, nil
	}
	slug, err := o.slugOf(ctx, projectID)
	if err != nil {
		return "", err
	}
	if slug != "" {
		o.slugs.Store(projectID, slug)
	}
	return slug, nil
}

// observeProjectHeader counts a request whose bound, non-full-scope key names a
// project other than its own. Lookup failures are ignored: this is a measurement.
func (h *Handler) observeProjectHeader(ctx context.Context, projectID int64, scope, headerSlug string) {
	o := h.foreign
	if o == nil || projectID <= 0 || headerSlug == "" || scope == domain.APIKeyScopeFull {
		return
	}
	ownSlug, err := o.slugFor(ctx, projectID)
	if err != nil || ownSlug == "" {
		return
	}
	if ownSlug == headerSlug {
		return
	}
	foreignProjectHeaderCounter.Add(ctx, 1, metric.WithAttributes(
		attribute.String("key_project", ownSlug), attribute.String("scope", scope)))
	if o.firstOfPair(ownSlug + "->" + headerSlug) {
		h.logger.InfoContext(ctx, "bound api key named another project",
			"key_project", ownSlug, "header_project", headerSlug, "scope", scope)
		if h.foreignShip != nil {
			h.foreignShip(foreignHeaderMessage, map[string]any{
				"key_project": ownSlug, "header_project": headerSlug, "scope": scope})
		}
	}
}

// firstOfPair reports whether pair is new, within the bound on tracked pairs.
func (o *foreignProjectObserver) firstOfPair(pair string) bool {
	o.pairsMu.Lock()
	defer o.pairsMu.Unlock()
	if _, seen := o.pairs[pair]; seen || len(o.pairs) >= maxForeignPairs {
		return false
	}
	o.pairs[pair] = struct{}{}
	return true
}
