package api

import "strings"

// The dashboard forms show example text as placeholders. These values are
// the examples themselves; a request that carries one was submitted from an
// older dashboard build that filled them in as real values, or by a client
// that copied the example. They are refused so no marker or alert is stored
// with example data.
const (
	sampleReleaseCommit = "abc123"
	sampleReleaseURL    = "https://example.com/release-notes"
	sampleAlertEmail    = "you@example.com"
	sampleAlertWebhook  = "https://hooks.slack.com/\u2026"
)

// sampleValueField returns the name of the first field in fields whose value
// is a form example, or "" when none is.
func sampleValueField(fields map[string]string) string {
	samples := map[string]string{
		"commitSha":   sampleReleaseCommit,
		"url":         sampleReleaseURL,
		"email_to":    sampleAlertEmail,
		"webhook_url": sampleAlertWebhook,
	}
	for name, sample := range samples {
		if value, ok := fields[name]; ok && strings.EqualFold(strings.TrimSpace(value), sample) {
			return name
		}
	}
	return ""
}
