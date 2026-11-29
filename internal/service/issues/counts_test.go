package issues

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func newCountsService(repo *fakeRepo) *Service {
	return New(repo, slog.New(slog.DiscardHandler))
}

func TestCountsServedFromCacheWithinTTL(t *testing.T) {
	repo := &fakeRepo{counts: domain.IssueCounts{Open: 3, All: 5}}
	svc := newCountsService(repo)
	ctx := domain.WithProjectID(context.Background(), 7)

	for range 3 {
		got, err := svc.Counts(ctx)
		if err != nil || got.Open != 3 || got.All != 5 {
			t.Fatalf("counts = %+v err %v", got, err)
		}
	}
	if repo.countCalls != 1 {
		t.Fatalf("repo hit %d times, want 1", repo.countCalls)
	}
}

func TestCountsAreCachedPerScope(t *testing.T) {
	repo := &fakeRepo{}
	svc := newCountsService(repo)
	base := context.Background()

	_, _ = svc.Counts(domain.WithProjectID(base, 1))
	_, _ = svc.Counts(domain.WithProjectID(base, 2))
	_, _ = svc.Counts(base)
	_, _ = svc.Counts(domain.WithProjectIDs(base, []int64{3, 4}))
	_, _ = svc.Counts(domain.WithProjectIDs(base, []int64{4, 3}))
	if repo.countCalls != 4 {
		t.Fatalf("repo hit %d times, want 4 (group order must not matter)", repo.countCalls)
	}
}

func TestCountsRefreshAfterTTL(t *testing.T) {
	repo := &fakeRepo{counts: domain.IssueCounts{All: 1}}
	svc := newCountsService(repo)
	ctx := domain.WithProjectID(context.Background(), 1)
	_, _ = svc.Counts(ctx)

	svc.counts.mu.Lock()
	e := svc.counts.entries["project:1"]
	e.fetched = time.Now().Add(-2 * countsTTL)
	svc.counts.entries["project:1"] = e
	svc.counts.mu.Unlock()

	repo.counts = domain.IssueCounts{All: 2}
	got, _ := svc.Counts(ctx)
	if got.All != 2 || repo.countCalls != 2 {
		t.Fatalf("counts = %+v, calls %d", got, repo.countCalls)
	}
}

func TestStatusChangeDropsTheCache(t *testing.T) {
	repo := &fakeRepo{issues: map[string]domain.Issue{"BB-1": {ID: "BB-1"}}, counts: domain.IssueCounts{Open: 1, All: 1}}
	svc := newCountsService(repo)
	ctx := domain.WithProjectID(context.Background(), 1)
	_, _ = svc.Counts(ctx)

	repo.counts = domain.IssueCounts{Resolved: 1, All: 1}
	if _, err := svc.Resolve(ctx, "BB-1"); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Counts(ctx)
	if got.Resolved != 1 || got.Open != 0 {
		t.Fatalf("counts after resolve = %+v", got)
	}
}

func TestCountsServeStaleWhenRefreshFails(t *testing.T) {
	repo := &fakeRepo{counts: domain.IssueCounts{All: 9}}
	svc := newCountsService(repo)
	ctx := domain.WithProjectID(context.Background(), 1)
	_, _ = svc.Counts(ctx)

	svc.counts.mu.Lock()
	e := svc.counts.entries["project:1"]
	e.fetched = time.Now().Add(-2 * countsTTL)
	svc.counts.entries["project:1"] = e
	svc.counts.mu.Unlock()

	repo.countsErr = errors.New("database is locked")
	got, err := svc.Counts(ctx)
	if err != nil || got.All != 9 {
		t.Fatalf("stale counts = %+v err %v", got, err)
	}
}

func TestCountsErrorWithoutCacheIsReturned(t *testing.T) {
	repo := &fakeRepo{countsErr: errors.New("boom")}
	svc := newCountsService(repo)
	if _, err := svc.Counts(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
}

// blockingRepo holds IssueStatusCounts until release is closed.
type blockingRepo struct {
	*fakeRepo
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (b *blockingRepo) IssueStatusCounts(context.Context) (domain.IssueCounts, error) {
	b.calls.Add(1)
	b.entered <- struct{}{}
	<-b.release
	return b.counts, nil
}

// A refresh of one scope holds up no other scope, and callers of the same scope
// share one query.
func TestCountsRefreshDoesNotBlockOtherScopes(t *testing.T) {
	repo := &blockingRepo{
		fakeRepo: &fakeRepo{counts: domain.IssueCounts{Open: 1, All: 1}},
		entered:  make(chan struct{}, 4),
		release:  make(chan struct{}),
	}
	svc := newCountsService(repo.fakeRepo)
	svc.repo = repo
	base := context.Background()

	done := make(chan struct{})
	for range 2 {
		go func() {
			_, _ = svc.Counts(domain.WithProjectID(base, 1))
			done <- struct{}{}
		}()
	}
	<-repo.entered // scope 1 is refreshing

	// Scope 2 must not wait for scope 1's query.
	other := make(chan struct{})
	go func() {
		_, _ = svc.Counts(domain.WithProjectID(base, 2))
		close(other)
	}()
	select {
	case <-repo.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("scope 2 never reached the repo while scope 1 was refreshing")
	}
	close(repo.release)
	<-other
	<-done
	<-done
	if got := repo.calls.Load(); got != 2 {
		t.Fatalf("repo hit %d times, want 2 (one per scope, scope 1 shared)", got)
	}
}

// A status change during a refresh drops the cache; the refresh that began
// before it must not put its older value back.
func TestCountsInvalidatedDuringRefreshIsNotCached(t *testing.T) {
	repo := &blockingRepo{
		fakeRepo: &fakeRepo{counts: domain.IssueCounts{Open: 1, All: 1}},
		entered:  make(chan struct{}, 4),
		release:  make(chan struct{}),
	}
	svc := newCountsService(repo.fakeRepo)
	svc.repo = repo
	ctx := domain.WithProjectID(context.Background(), 1)

	done := make(chan struct{})
	go func() {
		_, _ = svc.Counts(ctx)
		close(done)
	}()
	<-repo.entered
	svc.invalidateCounts()
	close(repo.release)
	<-done

	svc.counts.mu.Lock()
	n := len(svc.counts.entries)
	svc.counts.mu.Unlock()
	if n != 0 {
		t.Fatalf("a refresh that started before the invalidation was cached (%d entries)", n)
	}
}
