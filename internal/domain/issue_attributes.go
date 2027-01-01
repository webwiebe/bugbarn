package domain

import "time"

// IssueAttributeValue is one value of an attribute among an issue's events.
type IssueAttributeValue struct {
	Value    string    `json:"value"`
	Events   int       `json:"events"`
	LastSeen time.Time `json:"last_seen"`
}

// IssueAttribute counts the values of one attribute key: the most frequent
// ones, and how many distinct values there are.
type IssueAttribute struct {
	Key      string                `json:"key"`
	Distinct int                   `json:"distinct"`
	Values   []IssueAttributeValue `json:"values"`
}

// IssueAttributeSummary is counted over the issue's newest stored events.
// Sampled says that some of them stand for more events than one, so a value
// that occurred can be missing.
type IssueAttributeSummary struct {
	Attributes []IssueAttribute `json:"attributes"`
	Examined   int              `json:"examined_events"`
	Sampled    bool             `json:"sampled"`
}
