package alert

import (
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func TestOnlyProductionIsMailWorthy(t *testing.T) {
	t.Parallel()
	for env, want := range map[string]bool{
		"": true, "production": true, "staging": false, "testing": false, "test": false,
	} {
		issue := domain.Issue{RepresentativeEvent: event.Event{Severity: "error"}}
		// A monitor incident names its environment in the resource.
		if env != "" {
			issue.RepresentativeEvent.Resource = map[string]any{"deployment.environment": env}
		}
		if got := urgent(issue); got != want {
			t.Errorf("environment %q: mailed = %v, want %v", env, got, want)
		}
	}
}

func TestMailKind(t *testing.T) {
	t.Parallel()
	back := domain.Issue{Status: "regressed"}
	for _, tc := range []struct {
		condition string
		issue     domain.Issue
		want      domain.MailKind
	}{
		{"new_issue", domain.Issue{}, domain.MailKindNew},
		{"regression", domain.Issue{}, domain.MailKindReturned},
		{"message_contains", domain.Issue{}, domain.MailKindNew},
		{"message_contains", back, domain.MailKindReturned},
	} {
		if got := mailKind(tc.condition, tc.issue); got != tc.want {
			t.Errorf("%s %q: %q, want %q", tc.condition, tc.issue.Status, got, tc.want)
		}
	}
}
