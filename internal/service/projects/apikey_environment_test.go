package projects

import (
	"context"
	"errors"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
)

func TestSetAPIKeyEnvironmentValidatesTheName(t *testing.T) {
	t.Parallel()
	repo := &fakeRepo{}
	svc := New(repo, nil)
	ctx := context.Background()

	for _, env := range []string{"staging", ""} {
		if err := svc.SetAPIKeyEnvironment(ctx, 1, env); err != nil {
			t.Errorf("%q: %v", env, err)
		}
	}
	if err := svc.SetAPIKeyEnvironment(ctx, 1, "not a name!"); !errors.Is(err, apperr.ErrInvalidInput) {
		t.Errorf("bad name: %v, want invalid input", err)
	}
	repo.err = apperr.NotFound("api key not found", nil)
	if err := svc.SetAPIKeyEnvironment(ctx, 1, "staging"); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("repo error: %v, want not found", err)
	}
}
