package storage

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// listShape is what the list's four consumers read: the ORDER BY, the status
// condition, the index hint and the span label. It is computed once from the
// filter and the request scope, so those four cannot read the status and sort
// differently. A status or sort outside the domain constants is folded into the
// value the SQL already treated it as: no status filter, last_seen order.
type listShape struct {
	status      domain.IssueStatus
	sort        domain.IssueSort
	allProjects bool
	hasGroup    bool
	facets      int
}

// newListShape reads the filter's status and sort and the scope of the request.
func newListShape(filter domain.IssueFilter, allProjects, hasGroupFilter bool, facetFilters int) listShape {
	l := listShape{allProjects: allProjects, hasGroup: hasGroupFilter, facets: facetFilters}
	switch filter.Status {
	case domain.IssueStatusOpen, domain.IssueStatusRegressed, domain.IssueStatusMuted, domain.IssueStatusResolved:
		l.status = filter.Status
	default:
		l.status = domain.IssueStatusAll
	}
	switch filter.Sort {
	case domain.IssueSortFirstSeen, domain.IssueSortEventCount:
		l.sort = filter.Sort
	default:
		l.sort = domain.IssueSortLastSeen
	}
	return l
}

// defaultOrder reports whether the list sorts by last_seen, the order the
// covering indexes are built in.
func (l listShape) defaultOrder() bool { return l.sort == domain.IssueSortLastSeen }

// orderBy is the ORDER BY clause. The open list puts regressed issues first.
func (l listShape) orderBy() string {
	var orderBy string
	switch l.sort {
	case domain.IssueSortFirstSeen:
		orderBy = "i.first_seen DESC, i.id DESC"
	case domain.IssueSortEventCount:
		orderBy = "i.event_count DESC, i.id DESC"
	default:
		orderBy = "i.last_seen DESC, i.id DESC"
	}
	if l.status == domain.IssueStatusOpen {
		orderBy = "(CASE WHEN i.status = 'regressed' THEN 0 ELSE 1 END), " + orderBy
	}
	return orderBy
}

// statusCondition is the WHERE condition for the status filter, and false when
// the list has none.
func (l listShape) statusCondition() (string, bool) {
	switch l.status {
	case domain.IssueStatusOpen:
		return "i.status IN ('unresolved', 'regressed')", true
	case domain.IssueStatusRegressed:
		// Open issues that came back after a resolve or an until-regression mute.
		return "i.status IN ('unresolved', 'regressed') AND i.regression_count > 0", true
	case domain.IssueStatusMuted:
		return "i.status = 'muted'", true
	case domain.IssueStatusResolved:
		return "i.status = 'resolved'", true
	}
	return "", false
}

// allListIndexName is the covering last_seen index (00032) behind the list
// without a status filter. Without table statistics the planner prefers the
// unique (project_id, fingerprint) index there and sorts every issue in a
// temporary b-tree.
const allListIndexName = "idx_issues_last_seen_cover"

// usesAllListIndex reports whether the list is the all-projects list with no
// status filter in the default order, the one shape idx_issues_last_seen_cover
// serves.
func (l listShape) usesAllListIndex() bool {
	return l.status == domain.IssueStatusAll && l.allProjects && !l.hasGroup && l.facets == 0 && l.defaultOrder()
}

// indexInUse reports whether the schema has the named index. A reader can run
// newer code than the migrations the writer has applied, and naming a missing
// index is a query error, so the answer is checked until the index is seen.
func (s *core) indexInUse(ctx context.Context, name string, seen *atomic.Bool) bool {
	if seen.Load() {
		return true
	}
	var found string
	err := s.readDB().QueryRowContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&found)
	if err != nil || found != name {
		return false
	}
	seen.Store(true)
	return true
}

// projectOpenIndexName is the covering index (00033) behind the open list of
// one project: project_id, then the open list's order, then the list columns.
const projectOpenIndexName = "idx_issues_project_open_cover"

// usesProjectOpenIndex reports whether the list is the open list of one project
// in the default order.
func (l listShape) usesProjectOpenIndex() bool {
	return l.status == domain.IssueStatusOpen && !l.allProjects && !l.hasGroup && l.facets == 0 && l.defaultOrder()
}

// listIndexHint adds INDEXED BY to the list's FROM clause for the shapes that
// have a covering order index, and leaves it alone for every other.
func (s *core) listIndexHint(ctx context.Context, fromClause string, shape listShape) string {
	name := ""
	switch {
	case shape.usesOpenOrderIndex():
		name = s.openOrderIndexInUse(ctx)
	case shape.usesAllListIndex() &&
		s.indexInUse(ctx, allListIndexName, &s.allListIndex):
		name = allListIndexName
	case shape.usesProjectOpenIndex() &&
		s.indexInUse(ctx, projectOpenIndexName, &s.projectOpenIndex):
		name = projectOpenIndexName
	}
	if name == "" {
		return fromClause
	}
	return strings.Replace(fromClause, "issues i", "issues i INDEXED BY "+name, 1)
}

// label names the plan-relevant shape of a list query for its span: whether
// the order index is named, and which sort and status filter apply. The span
// shows which variant production ran without its text.
func (l listShape) label(fromClause string) string {
	variant := "default"
	if strings.Contains(fromClause, "INDEXED BY idx_issues_") {
		variant = "order_index"
	}
	return variant + "|status=" + string(l.status) + "|sort=" + string(l.sort)
}

// The open list's order index, newest first. idx_issues_open_cover (00031)
// holds every column the list reads, so 101 rows come from consecutive index
// pages. idx_issues_open_list (00030) holds only first_release and severity, and
// idx_issues_open_order (00028) neither; both stay until no pod of the previous
// release names them in INDEXED BY. A reader can run newer code than the schema
// the writer has migrated to, so the list uses the best one that exists.
const (
	openOrderIndexName       = "idx_issues_open_cover"
	listOpenOrderIndexName   = "idx_issues_open_list"
	legacyOpenOrderIndexName = "idx_issues_open_order"
)

// usesOpenOrderIndex reports whether the list is the all-projects open list in
// the default order, the one shape idx_issues_open_order serves. The planner
// does not pick that index on its own without table statistics, so the query
// names it.
func (l listShape) usesOpenOrderIndex() bool {
	return l.status == domain.IssueStatusOpen && l.allProjects && !l.hasGroup && l.facets == 0 && l.defaultOrder()
}

// openOrderIndexInUse names the best order index the schema has, or "" when
// none exists. Naming a missing index is a query error, so the answer is
// checked until the current index is seen.
func (s *core) openOrderIndexInUse(ctx context.Context) string {
	if s.openOrderIndex.Load() {
		return openOrderIndexName
	}
	rows, err := s.readDB().QueryContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'index' AND name IN (?, ?, ?)`,
		openOrderIndexName, listOpenOrderIndexName, legacyOpenOrderIndexName)
	if err != nil {
		return ""
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			have[name] = true
		}
	}
	for _, name := range []string{openOrderIndexName, listOpenOrderIndexName, legacyOpenOrderIndexName} {
		if have[name] {
			if name == openOrderIndexName {
				s.openOrderIndex.Store(true)
			}
			return name
		}
	}
	return ""
}
