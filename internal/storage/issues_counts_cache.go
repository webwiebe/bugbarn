package storage

import (
	"context"
	"sync"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// The issue status counts are cached per scope. A cached count is used while
// issue_counts_version has not moved, so a new, closed, reopened or removed
// issue clears it. issueCountsMaxAge bounds the age of what the version does
// not cover, such as a project that moved to another group.
const (
	issueCountsMaxAge  = 30 * time.Second
	issueCountsEntries = 256
)

type issueCountsCache struct {
	mu      sync.Mutex
	entries map[string]issueCountsEntry
}

type issueCountsEntry struct {
	counts  domain.IssueCounts
	version int64
	at      time.Time
}

func (c *issueCountsCache) get(key string, version int64) (domain.IssueCounts, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || e.version != version || time.Since(e.at) >= issueCountsMaxAge {
		return domain.IssueCounts{}, false
	}
	return e.counts, true
}

func (c *issueCountsCache) put(key string, e issueCountsEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || len(c.entries) >= issueCountsEntries {
		c.entries = make(map[string]issueCountsEntry)
	}
	c.entries[key] = e
}

// issueCountsVersion reads the change counter of the counted columns. It
// reports false when the schema has none yet (a reader that runs before the
// writer's migration) or the read fails; the counts are then not cached.
func (s *core) issueCountsVersion(ctx context.Context) (int64, bool) {
	var version int64
	err := s.readDB().QueryRowContext(ctx, `SELECT version FROM issue_counts_version WHERE id = 1`).Scan(&version)
	return version, err == nil
}
