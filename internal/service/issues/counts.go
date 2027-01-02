package issues

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/sync/singleflight"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// countsTTL is how long a per-scope status count is reused. The issues page
// shows these as totals, and a minute of lag is fine; resolving, muting or
// reopening through this process drops the cache so the acting user sees the
// change at once.
const countsTTL = time.Minute

// countsRefreshTimeout bounds one refresh. The refresh runs detached from the
// request, so a client that hangs up mid-fetch cannot leave the cache empty.
const countsRefreshTimeout = 10 * time.Second

// countsMaxScopes caps the cache. Scopes are projects and project groups, so
// the cap is far above real use; it only stops unbounded growth.
const countsMaxScopes = 256

type countsEntry struct {
	counts  domain.IssueCounts
	fetched time.Time
}

// countsWarmEvery is how often a recently asked scope is refreshed in the
// background, and countsWarmFor how long after its last request it keeps being
// refreshed. The page is opened a couple of times an hour per pod, so a one
// minute cache expired before every request and each one waited for the
// full-table count (100 to 140 ms in the production traces). Refreshing a
// scope every 45 seconds for half an hour after its last request keeps the
// answer one memory read for the visit that follows; an idle scope stops costing
// anything.
const (
	countsWarmEvery = 3 * countsTTL / 4
	countsWarmFor   = 30 * time.Minute
)

type countsCache struct {
	mu      sync.Mutex
	entries map[string]countsEntry
	asked   map[string]time.Time // last request per scope
	warming map[string]bool      // scopes with a refresh timer pending
	// warmEvery and warmFor override the defaults in tests.
	warmEvery, warmFor time.Duration
	// generation counts invalidations. A refresh that began before one holds a
	// value the status change made stale, so it is served to its callers and not
	// cached.
	generation uint64
	flight     singleflight.Group
}

// scopeKey names the project or group scope carried by ctx, and its environment.
func scopeKey(ctx context.Context) string {
	if environment := domain.EnvironmentFromContext(ctx); environment != "" {
		return projectScopeKey(ctx) + " env:" + environment
	}
	return projectScopeKey(ctx)
}

func projectScopeKey(ctx context.Context) string {
	if ids, ok := domain.ProjectIDsFromContext(ctx); ok {
		sorted := slices.Clone(ids)
		slices.Sort(sorted)
		parts := make([]string, len(sorted))
		for i, id := range sorted {
			parts[i] = strconv.FormatInt(id, 10)
		}
		return "group:" + strings.Join(parts, ",")
	}
	if id, ok := domain.ProjectIDFromContext(ctx); ok {
		return fmt.Sprintf("project:%d", id)
	}
	return "default"
}

// Counts returns the per-status issue counts for the scope in ctx, from a cache
// that is at most countsTTL old. When a refresh fails and an older value exists,
// the older value is served: a stale total beats a failed page.
func (s *Service) Counts(ctx context.Context) (domain.IssueCounts, error) {
	ctx, span := tracing.Tracer().Start(ctx, "service.issues.Counts")
	defer span.End()
	key := scopeKey(ctx)
	c := &s.counts
	c.mu.Lock()
	e, cached := c.entries[key]
	generation := c.generation
	if c.asked == nil {
		c.asked = make(map[string]time.Time)
	}
	c.asked[key] = time.Now()
	c.mu.Unlock()
	if cached && time.Since(e.fetched) < countsTTL {
		s.warmCounts(ctx, key)
		span.SetAttributes(attribute.Bool("cache_hit", true))
		return e.counts, nil
	}

	// The refresh runs without the cache lock: it used to hold it for the whole
	// query, so every other request, for any scope, waited behind one refresh
	// (the issues list spent time that no span showed). Concurrent callers of
	// one scope share one query.
	v, err, _ := c.flight.Do(key, func() (any, error) {
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), countsRefreshTimeout)
		defer cancel()
		return s.repo.IssueStatusCounts(refreshCtx)
	})
	defer s.warmCounts(ctx, key)
	if err != nil {
		if cached {
			s.logger.WarnContext(ctx, "serving stale issue counts: refresh failed", "scope", key, "error", err)
			return e.counts, nil
		}
		tracing.SetError(span, err)
		apperr.LogFailure(ctx, s.logger, "count issues by status", err, "scope", key)
		return domain.IssueCounts{}, err
	}
	counts := v.(domain.IssueCounts)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation == generation {
		if c.entries == nil || len(c.entries) >= countsMaxScopes {
			c.entries = make(map[string]countsEntry)
		}
		c.entries[key] = countsEntry{counts: counts, fetched: time.Now()}
	}
	return counts, nil
}

// invalidateCounts drops every cached count after a status change.
func (s *Service) invalidateCounts() {
	s.counts.mu.Lock()
	s.counts.entries = nil
	s.counts.generation++
	s.counts.mu.Unlock()
}

// warmCounts starts the background refresh of a scope, unless one is pending.
// The timer chain ends on its own once the scope has not been asked for in
// countsWarmFor.
func (s *Service) warmCounts(ctx context.Context, key string) {
	c := &s.counts
	c.mu.Lock()
	if c.warming[key] {
		c.mu.Unlock()
		return
	}
	if c.warming == nil {
		c.warming = make(map[string]bool)
	}
	c.warming[key] = true
	every := c.warmEvery
	c.mu.Unlock()
	if every <= 0 {
		every = countsWarmEvery
	}
	scope := context.WithoutCancel(ctx)
	time.AfterFunc(every, func() { s.warmCountsTick(scope, key, every) })
}

func (s *Service) warmCountsTick(ctx context.Context, key string, every time.Duration) {
	c := &s.counts
	c.mu.Lock()
	keep := c.warmFor
	if keep <= 0 {
		keep = countsWarmFor
	}
	if time.Since(c.asked[key]) > keep {
		delete(c.warming, key)
		c.mu.Unlock()
		return
	}
	generation := c.generation
	c.mu.Unlock()

	v, err, _ := c.flight.Do(key, func() (any, error) {
		refreshCtx, cancel := context.WithTimeout(ctx, countsRefreshTimeout)
		defer cancel()
		return s.repo.IssueStatusCounts(refreshCtx)
	})
	if err == nil {
		c.mu.Lock()
		if c.generation == generation {
			if c.entries == nil || len(c.entries) >= countsMaxScopes {
				c.entries = make(map[string]countsEntry)
			}
			c.entries[key] = countsEntry{counts: v.(domain.IssueCounts), fetched: time.Now()}
		}
		c.mu.Unlock()
	}
	time.AfterFunc(every, func() { s.warmCountsTick(ctx, key, every) })
}
