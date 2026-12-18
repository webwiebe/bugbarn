package storage

import (
	"context"
	"testing"
)

func TestAPIKeyHintsFollowTheKey(t *testing.T) {
	t.Parallel()

	store := mustOpenStore(t)
	defer store.Close()
	ctx := context.Background()
	home, err := store.ProjectBySlug(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateAPIKey(ctx, "web", home.ID, "hash-1", "ingest")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKeyHint(ctx, key.ID, "ab12…wxyz"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKeyHint(ctx, key.ID, "cd34…qrst"); err != nil {
		t.Fatal(err)
	}
	hints, err := store.APIKeyHints(ctx)
	if err != nil || hints[key.ID] != "cd34…qrst" {
		t.Fatalf("hints = %v, %v", hints, err)
	}
	if err := store.DeleteAPIKey(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	if hints, _ = store.APIKeyHints(ctx); len(hints) != 0 {
		t.Errorf("hint outlived its key: %v", hints)
	}
}
