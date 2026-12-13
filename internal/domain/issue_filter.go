package domain

// IssueStatus is the status filter of an issue list. The empty value and
// IssueStatusAll both mean no status filter; a value outside this set is read
// the same way, so a mistyped query parameter lists everything.
type IssueStatus string

const (
	// IssueStatusAny is the zero value: the caller set no status.
	IssueStatusAny IssueStatus = ""
	// IssueStatusAll lists every status.
	IssueStatusAll IssueStatus = "all"
	// IssueStatusOpen lists unresolved and regressed issues.
	IssueStatusOpen IssueStatus = "open"
	// IssueStatusRegressed lists open issues that came back after a resolve or
	// an until-regression mute.
	IssueStatusRegressed IssueStatus = "regressed"
	// IssueStatusMuted lists muted issues.
	IssueStatusMuted IssueStatus = "muted"
	// IssueStatusResolved lists resolved issues.
	IssueStatusResolved IssueStatus = "resolved"
)

// IssueStatuses returns every status filter value. A consumer that switches on
// IssueStatus has a test that walks this list, so a new value cannot be added
// without each consumer deciding what it means.
func IssueStatuses() []IssueStatus {
	return []IssueStatus{
		IssueStatusAny, IssueStatusAll, IssueStatusOpen,
		IssueStatusRegressed, IssueStatusMuted, IssueStatusResolved,
	}
}

// IssueSort is the sort order of an issue list. The empty value and any value
// outside this set sort by last_seen.
type IssueSort string

const (
	// IssueSortDefault is the zero value: the caller set no order.
	IssueSortDefault IssueSort = ""
	// IssueSortLastSeen puts the most recently seen issue first.
	IssueSortLastSeen IssueSort = "last_seen"
	// IssueSortFirstSeen puts the newest issue first.
	IssueSortFirstSeen IssueSort = "first_seen"
	// IssueSortEventCount puts the issue with the most events first.
	IssueSortEventCount IssueSort = "event_count"
)

// IssueSorts returns every sort value, for the same reason as IssueStatuses.
func IssueSorts() []IssueSort {
	return []IssueSort{IssueSortDefault, IssueSortLastSeen, IssueSortFirstSeen, IssueSortEventCount}
}
