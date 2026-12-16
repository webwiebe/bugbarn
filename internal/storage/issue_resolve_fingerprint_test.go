package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestResolveIssueByFingerprintLeavesMutedAndResolvedAlone(t *testing.T) {
	t.Parallel()
	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	open := persistIssue(t, store, ctx, "open one", at)
	muted := persistIssue(t, store, ctx, "muted one", at)
	if _, err := store.MuteIssue(ctx, muted.ID, "forever"); err != nil {
		t.Fatal(err)
	}

	changed, err := store.ResolveIssueByFingerprint(ctx, open.Fingerprint)
	if err != nil || !changed {
		t.Fatalf("open issue: changed=%v err=%v, want changed", changed, err)
	}
	if got, _ := store.GetIssue(ctx, open.ID); got.Status != "resolved" {
		t.Fatalf("status = %q, want resolved", got.Status)
	}
	if changed, _ := store.ResolveIssueByFingerprint(ctx, open.Fingerprint); changed {
		t.Fatal("a resolved issue must report no change")
	}
	if changed, _ := store.ResolveIssueByFingerprint(ctx, muted.Fingerprint); changed {
		t.Fatal("a muted issue is the owner's choice and must stay muted")
	}
	if got, _ := store.GetIssue(ctx, muted.ID); got.Status != "muted" {
		t.Fatalf("muted issue status = %q, want muted", got.Status)
	}
	if changed, _ := store.ResolveIssueByFingerprint(ctx, "no-such-fingerprint"); changed {
		t.Fatal("an unknown fingerprint changes nothing")
	}
}
