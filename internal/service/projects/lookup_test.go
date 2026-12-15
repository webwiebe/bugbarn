package projects

import (
	"context"
	"errors"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

type aliasedRepo struct {
	*fakeRepo
	aliases map[string]int64
	all     []domain.Project
	listErr error
}

func (r *aliasedRepo) ResolveAlias(_ context.Context, slug string) (int64, error) {
	if id, ok := r.aliases[slug]; ok {
		return id, nil
	}
	return 0, apperr.NotFound("alias not found", nil)
}

func (r *aliasedRepo) ListProjects(context.Context) ([]domain.Project, error) {
	return r.all, r.listErr
}

func TestLookupFollowsAliasesAndNeverCreates(t *testing.T) {
	t.Parallel()
	web := domain.Project{ID: 7, Slug: "web"}
	repo := &aliasedRepo{
		fakeRepo: &fakeRepo{projects: map[string]domain.Project{"web": web}},
		aliases:  map[string]int64{"old-web": 7, "gone": 99},
		all:      []domain.Project{web},
	}
	svc := New(repo, nil)
	ctx := context.Background()

	if p, err := svc.Lookup(ctx, "web"); err != nil || p.ID != 7 {
		t.Errorf("by slug: %+v, %v", p, err)
	}
	if p, err := svc.Lookup(ctx, "old-web"); err != nil || p.ID != 7 {
		t.Errorf("through an alias: %+v, %v", p, err)
	}
	for _, slug := range []string{"nobody", "gone"} {
		if _, err := svc.Lookup(ctx, slug); !errors.Is(err, apperr.ErrNotFound) {
			t.Errorf("%q: got %v, want not found", slug, err)
		}
	}

	repo.listErr = errors.New("db down")
	if _, err := svc.Lookup(ctx, "old-web"); err == nil || errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("a failed project list must not read as not found: %v", err)
	}

	repo.err = errors.New("db down")
	if _, err := svc.Lookup(ctx, "web"); err == nil || errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("a failed lookup must not read as not found: %v", err)
	}
}
