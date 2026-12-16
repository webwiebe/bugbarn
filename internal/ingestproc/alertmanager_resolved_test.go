package ingestproc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/spool"
)

// An Alertmanager notice that says resolved closes the issue of the same
// fingerprint, and a later firing reopens it as a regression (spec 001 FR-059).

const amFingerprint = "alertmanager:0123abcd"

func amRecord(t *testing.T, id, status string) spool.Record {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"body":              "DiskFull: node k3s1 is out of disk",
		"severityText":      "critical",
		"observedTimestamp": time.Now().UTC().Format(time.RFC3339),
		"fingerprint":       amFingerprint,
		"attributes": map[string]any{
			"alertmanager": map[string]any{"fingerprint": "0123abcd", "status": status},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return spool.Record{IngestID: id, ReceivedAt: time.Now().UTC(), BodyBase64: base64.StdEncoding.EncodeToString(raw), ProjectSlug: "alerts"}
}

func amIssue(t *testing.T, proc *Processor, projectID int64) domain.Issue {
	t.Helper()
	issue, err := proc.store.IssueByFingerprint(context.Background(), projectID, amFingerprint)
	if err != nil {
		t.Fatalf("issue by fingerprint: %v", err)
	}
	return issue
}

func TestResolvedNoticeResolvesTheIssueAndFiringReopensIt(t *testing.T) {
	t.Parallel()
	proc, _ := newProcessor(t)
	ctx := context.Background()

	fired := proc.PersistRecord(ctx, amRecord(t, "f1", "firing"))
	if fired.Outcome != OutcomeSuccess {
		t.Fatalf("firing: outcome %v err=%v", fired.Outcome, fired.Err)
	}
	if got := amIssue(t, proc, fired.ProjectID); got.Status != "unresolved" || got.EventCount != 1 {
		t.Fatalf("after firing: status %q events %d, want unresolved and 1", got.Status, got.EventCount)
	}

	resolved := proc.PersistRecord(ctx, amRecord(t, "r1", "resolved"))
	if resolved.Outcome != OutcomeSuccess {
		t.Fatalf("resolved: outcome %v err=%v", resolved.Outcome, resolved.Err)
	}
	got := amIssue(t, proc, fired.ProjectID)
	if got.Status != "resolved" || got.EventCount != 1 {
		t.Fatalf("after resolved: status %q events %d, want resolved and 1 (a resolved notice is no occurrence)", got.Status, got.EventCount)
	}

	again := proc.PersistRecord(ctx, amRecord(t, "r2", "resolved"))
	if again.Outcome != OutcomeSuccess || amIssue(t, proc, fired.ProjectID).Status != "resolved" {
		t.Fatalf("a repeated resolved notice must leave the issue resolved, outcome %v", again.Outcome)
	}

	refired := proc.PersistRecord(ctx, amRecord(t, "f2", "firing"))
	if refired.Outcome != OutcomeSuccess || !refired.Regressed {
		t.Fatalf("a new firing must reopen as a regression, outcome %v regressed %v", refired.Outcome, refired.Regressed)
	}
	if got := amIssue(t, proc, fired.ProjectID); got.Status == "resolved" || got.RegressionCount != 1 || got.EventCount != 2 {
		t.Fatalf("after refiring: status %q regressions %d events %d, want open, 1 and 2", got.Status, got.RegressionCount, got.EventCount)
	}
}

func TestResolvedNoticeWithoutAnIssueCreatesNothing(t *testing.T) {
	t.Parallel()
	proc, store := newProcessor(t)
	res := proc.PersistRecord(context.Background(), amRecord(t, "r0", "resolved"))
	if res.Outcome != OutcomeSuccess {
		t.Fatalf("outcome %v err=%v, want success so the notice is not retried", res.Outcome, res.Err)
	}
	if _, err := store.IssueByFingerprint(context.Background(), res.ProjectID, amFingerprint); err == nil {
		t.Fatal("a resolved notice must not create an issue")
	}
}
