package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
)

// A lookup that fails for any reason other than "no such project" must come back
// as that failure. EnsureProject used to read every lookup error as a missing
// project and go on to create one, so an existing project looked up under a
// canceled context failed inside the create path (uniqueIssuePrefix) instead.
func TestEnsureProjectReturnsALookupFailureInsteadOfCreating(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if _, err := store.CreateProject(context.Background(), "Demo", "demo"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for name, ensure := range map[string]func(context.Context, string) error{
		"EnsureProject": func(c context.Context, slug string) error {
			_, err := store.EnsureProject(c, slug)
			return err
		},
		"EnsureProjectPending": func(c context.Context, slug string) error {
			_, err := store.EnsureProjectPending(c, slug)
			return err
		},
	} {
		err := ensure(ctx, "demo")
		if err == nil {
			t.Fatalf("%s: want the lookup failure, got nil", name)
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: error %q does not wrap context.Canceled", name, err)
		}
		if strings.Contains(err.Error(), "uniqueIssuePrefix") || errors.Is(err, apperr.ErrConflict) {
			t.Errorf("%s: lookup failure was treated as a missing project and went on to create: %v", name, err)
		}
	}
}

func TestEnsureProjectStillCreatesAMissingProject(t *testing.T) {
	t.Parallel()

	store, err := Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	p, err := store.EnsureProject(context.Background(), "fresh")
	if err != nil || p.Slug != "fresh" {
		t.Fatalf("ensure missing project = %+v, %v", p, err)
	}
}
