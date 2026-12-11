package domain

// ProjectUsage holds per-project usage counts.
type ProjectUsage struct {
	ProjectID  int64 `json:"project_id"`
	IssueCount int   `json:"issue_count"`
	EventCount int   `json:"event_count"`
	LogCount   int   `json:"log_count"`
	// IssueStatus splits IssueCount by status.
	IssueStatus IssueCounts `json:"issue_status"`
}
