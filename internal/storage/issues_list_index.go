package storage

import (
	"context"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// allListIndexName is the covering last_seen index (00032) behind the list
// without a status filter. Without table statistics the planner prefers the
// unique (project_id, fingerprint) index there and sorts every issue in a
// temporary b-tree.
const allListIndexName = "idx_issues_last_seen_cover"

// useAllListIndex reports whether the list is the all-projects list with no
// status filter in the default order, the one shape idx_issues_last_seen_cover
// serves.
func useAllListIndex(filter domain.IssueFilter, allProjects, hasGroupFilter bool, facetFilters int) bool {
	if filter.Status != "" && filter.Status != "all" {
		return false
	}
	if !allProjects || hasGroupFilter || facetFilters > 0 {
		return false
	}
	return filter.Sort != "first_seen" && filter.Sort != "event_count"
}

// allListIndexInUse reports whether the schema has the index. A reader can run
// newer code than the migrations the writer has applied, and naming a missing
// index is a query error, so the answer is checked until the index is seen.
func (s *core) allListIndexInUse(ctx context.Context) bool {
	if s.allListIndex.Load() {
		return true
	}
	var name string
	err := s.readDB().QueryRowContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, allListIndexName).Scan(&name)
	if err != nil || name != allListIndexName {
		return false
	}
	s.allListIndex.Store(true)
	return true
}

// listIndexHint adds INDEXED BY to the list's FROM clause for the shapes that
// have a covering order index, and leaves it alone for every other.
func (s *core) listIndexHint(
	ctx context.Context, fromClause string, filter domain.IssueFilter, allProjects, hasGroupFilter bool, facetFilters int,
) string {
	name := ""
	switch {
	case useOpenOrderIndex(filter, allProjects, hasGroupFilter, facetFilters):
		name = s.openOrderIndexInUse(ctx)
	case useAllListIndex(filter, allProjects, hasGroupFilter, facetFilters) && s.allListIndexInUse(ctx):
		name = allListIndexName
	}
	if name == "" {
		return fromClause
	}
	return strings.Replace(fromClause, "issues i", "issues i INDEXED BY "+name, 1)
}
