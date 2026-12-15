package ingestproc

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

type failFirstLogs struct {
	err   error
	calls int
}

func (l *failFirstLogs) Insert(context.Context, []domain.LogEntry) error {
	l.calls++
	if l.calls == 1 {
		return l.err
	}
	return nil
}

func holdLog(t *testing.T, store *storage.Store, projectID int64, msg string) {
	t.Helper()
	body := `{"logs":[{"level":"error","msg":"` + msg + `"}]}`
	err := store.HoldEvent(context.Background(), storage.HeldRecord{
		ProjectID: projectID, Slug: "poison", Kind: storage.HeldKindLog, ReceivedAt: time.Now().UTC(),
		ContentType: "application/json", BodyBase64: base64.StdEncoding.EncodeToString([]byte(body)),
	})
	if err != nil {
		t.Fatal(err)
	}
}

// One held record that can never persist must not stop the records behind it.
func TestReplayHeldDropsAPoisonRecordAndContinues(t *testing.T) {
	t.Parallel()
	proc, store := pendingProcessor(t)
	ctx := context.Background()
	proj, err := store.EnsureProjectPending(ctx, "poison")
	if err != nil {
		t.Fatal(err)
	}
	holdLog(t, store, proj.ID, "first")
	holdLog(t, store, proj.ID, "second")
	if err := store.ApproveProject(ctx, "poison"); err != nil {
		t.Fatal(err)
	}

	logs := &failFirstLogs{err: errors.New("constraint failed")}
	got, err := NewReplayer(store, proc, logs, nil).ReplayHeld(ctx, proj.ID)
	if err != nil {
		t.Fatalf("replay stopped on a permanent failure: %v", err)
	}
	if got != 1 || logs.calls != 2 {
		t.Errorf("replayed %d with %d insert calls, want 1 replayed after 2 calls", got, logs.calls)
	}
	if n, _ := store.CountHeldByProject(ctx, proj.ID); n != 0 {
		t.Errorf("held count = %d, want 0", n)
	}
}

// A transient failure keeps the record and stops the drain for a later retry.
func TestReplayHeldKeepsARecordOnATransientFailure(t *testing.T) {
	t.Parallel()
	proc, store := pendingProcessor(t)
	ctx := context.Background()
	proj, err := store.EnsureProjectPending(ctx, "poison")
	if err != nil {
		t.Fatal(err)
	}
	holdLog(t, store, proj.ID, "only")
	if err := store.ApproveProject(ctx, "poison"); err != nil {
		t.Fatal(err)
	}
	logs := &failFirstLogs{err: context.DeadlineExceeded}
	if _, err := NewReplayer(store, proc, logs, nil).ReplayHeld(ctx, proj.ID); err == nil {
		t.Fatal("a transient failure must be returned")
	}
	if n, _ := store.CountHeldByProject(ctx, proj.ID); n != 1 {
		t.Errorf("held count = %d, want 1", n)
	}
}
