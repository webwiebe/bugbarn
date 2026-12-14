package storage

import (
	"strings"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// TestListShapeHandlesEveryStatus walks domain.IssueStatuses through each
// consumer of the shape, so a status added to the domain list fails here until
// the order, the condition and the index rules decide what it means.
func TestListShapeHandlesEveryStatus(t *testing.T) {
	filtered := map[domain.IssueStatus]string{
		domain.IssueStatusOpen:      "i.status IN ('unresolved', 'regressed')",
		domain.IssueStatusRegressed: "i.regression_count > 0",
		domain.IssueStatusMuted:     "i.status = 'muted'",
		domain.IssueStatusResolved:  "i.status = 'resolved'",
	}
	for _, status := range domain.IssueStatuses() {
		shape := newListShape(domain.IssueFilter{Status: status}, true, false, 0)

		cond, hasCond := shape.statusCondition()
		want, isFiltered := filtered[status]
		if hasCond != isFiltered || !strings.Contains(cond, want) {
			t.Errorf("status %q: condition = %q (%v), want a condition containing %q (%v)", status, cond, hasCond, want, isFiltered)
		}

		openFirst := strings.HasPrefix(shape.orderBy(), "(CASE WHEN i.status = 'regressed'")
		if openFirst != (status == domain.IssueStatusOpen) {
			t.Errorf("status %q: regressed-first order = %v", status, openFirst)
		}

		// Each status has one index rule, and only the unfiltered and open
		// lists have an all-projects covering index.
		wantAll := !isFiltered
		wantOpen := status == domain.IssueStatusOpen
		if shape.usesAllListIndex() != wantAll || shape.usesOpenOrderIndex() != wantOpen {
			t.Errorf("status %q: all-list index %v, open index %v", status, shape.usesAllListIndex(), shape.usesOpenOrderIndex())
		}
		single := newListShape(domain.IssueFilter{Status: status}, false, false, 0)
		if single.usesProjectOpenIndex() != wantOpen {
			t.Errorf("status %q: project open index %v, want %v", status, single.usesProjectOpenIndex(), wantOpen)
		}
	}
}

// TestListShapeHandlesEverySort does the same for the sort values.
func TestListShapeHandlesEverySort(t *testing.T) {
	orders := map[domain.IssueSort]string{
		domain.IssueSortDefault:    "i.last_seen DESC, i.id DESC",
		domain.IssueSortLastSeen:   "i.last_seen DESC, i.id DESC",
		domain.IssueSortFirstSeen:  "i.first_seen DESC, i.id DESC",
		domain.IssueSortEventCount: "i.event_count DESC, i.id DESC",
	}
	for _, sort := range domain.IssueSorts() {
		shape := newListShape(domain.IssueFilter{Sort: sort}, true, false, 0)
		if got := shape.orderBy(); got != orders[sort] {
			t.Errorf("sort %q: order = %q, want %q", sort, got, orders[sort])
		}
		covering := sort == domain.IssueSortDefault || sort == domain.IssueSortLastSeen
		if shape.defaultOrder() != covering || shape.usesAllListIndex() != covering {
			t.Errorf("sort %q: default order %v, all-list index %v, want %v", sort, shape.defaultOrder(), shape.usesAllListIndex(), covering)
		}
	}
}

// TestListShapeFoldsUnknownValues keeps a mistyped query parameter on the
// unfiltered, last_seen list.
func TestListShapeFoldsUnknownValues(t *testing.T) {
	shape := newListShape(domain.IssueFilter{Status: "bogus", Sort: "bogus"}, true, false, 0)
	if _, ok := shape.statusCondition(); ok {
		t.Error("an unknown status filters the list")
	}
	if got := shape.label("issues i"); got != "default|status=all|sort=last_seen" {
		t.Errorf("label = %q", got)
	}
}
