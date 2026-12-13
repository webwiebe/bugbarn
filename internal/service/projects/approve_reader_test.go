package projects

import (
	"context"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// lookupCountingRepo counts ProjectBySlug calls, which only the replay reads.
type lookupCountingRepo struct {
	*fakeRepo
	lookups int
}

func (r *lookupCountingRepo) ProjectBySlug(ctx context.Context, slug string) (domain.Project, error) {
	r.lookups++
	return r.fakeRepo.ProjectBySlug(ctx, slug)
}

// A reader has no replayer: it forwards approvals to the writer, but the service
// still approves the project in its own repo. The approval takes the same path
// as on the writer and ends without a replay, which includes the project lookup
// the replay needs.
func TestApproveOnReaderApprovesWithoutReplay(t *testing.T) {
	t.Parallel()

	repo := &lookupCountingRepo{fakeRepo: &fakeRepo{projects: map[string]domain.Project{
		"svc": {ID: 9, Slug: "svc", Status: "pending"},
	}}}
	svc := New(repo, nil) // no SetHeldReplayer, as in reader mode

	if err := svc.Approve(context.Background(), "svc"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if repo.lookups != 0 {
		t.Errorf("project lookups = %d, want 0 without a replayer", repo.lookups)
	}
}
