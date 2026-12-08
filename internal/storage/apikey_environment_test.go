package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func boundEnvironments(t *testing.T, store *Store, sha string, id int64) [3]string {
	t.Helper()
	ctx := context.Background()
	_, _, _, looked, found, err := store.LookupAPIKeySHA256(ctx, sha)
	if err != nil || !found {
		t.Fatalf("lookup: %v found=%v", err, found)
	}
	byID, err := store.APIKeyByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := store.ListAPIKeys(ctx)
	if err != nil || len(keys) != 1 {
		t.Fatalf("list: %v %d", err, len(keys))
	}
	return [3]string{looked, byID.Environment, keys[0].Environment}
}

func TestSetAPIKeyEnvironment(t *testing.T) {
	t.Parallel()
	store := openTestStore(t)
	ctx := context.Background()
	key, err := store.CreateAPIKey(ctx, "k", store.DefaultProjectID(), "sha-env", domain.APIKeyScopeIngest)
	if err != nil {
		t.Fatal(err)
	}
	if got := boundEnvironments(t, store, "sha-env", key.ID); got != [3]string{} {
		t.Fatalf("new key = %q, want unbound", got)
	}
	if err := store.SetAPIKeyEnvironment(ctx, key.ID, "staging"); err != nil {
		t.Fatal(err)
	}
	if got := boundEnvironments(t, store, "sha-env", key.ID); got != [3]string{"staging", "staging", "staging"} {
		t.Fatalf("bound key = %q", got)
	}
	if err := store.SetAPIKeyEnvironment(ctx, key.ID+99, "staging"); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("unknown id: %v, want not found", err)
	}
}

// A reader can run this code before the writer has added the column. Keys must
// keep authenticating.
func TestAPIKeyReadsWithoutTheEnvironmentColumn(t *testing.T) {
	t.Parallel()
	store := openTestStore(t)
	ctx := context.Background()
	key, err := store.CreateAPIKey(ctx, "k", store.DefaultProjectID(), "sha-old", domain.APIKeyScopeIngest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, `ALTER TABLE api_keys DROP COLUMN environment`); err != nil {
		t.Fatal(err)
	}
	if got := boundEnvironments(t, store, "sha-old", key.ID); got != [3]string{} {
		t.Fatalf("got %q, want unbound", got)
	}
}

// A merge with an environment binds the source's keys, so their senders stay in
// that environment. A key that already has one keeps it.
func TestMergeBindsSourceKeys(t *testing.T) {
	t.Parallel()
	store := openTestStore(t)
	ctx := context.Background()
	source, err := store.CreateProject(ctx, "Legacy", "legacy-app")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := store.CreateAPIKey(ctx, "plain", source.ID, "sha-plain", domain.APIKeyScopeIngest)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := store.CreateAPIKey(ctx, "bound", source.ID, "sha-bound", domain.APIKeyScopeIngest)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKeyEnvironment(ctx, bound.ID, "e2e"); err != nil {
		t.Fatal(err)
	}
	if err := store.MergeProjectsAs(ctx, "legacy-app", "default", "staging"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{plain.ID: "staging", bound.ID: "e2e"} {
		got, err := store.APIKeyByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Environment != want {
			t.Errorf("key %s: environment = %q, want %q", got.Name, got.Environment, want)
		}
	}
}
