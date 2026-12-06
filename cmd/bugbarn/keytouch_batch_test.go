package main

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// The writer records a key's use in memory and writes it once on shutdown (or
// every keytouch.FlushInterval), not once per request.
func TestBatchedKeyTouchWritesOnShutdown(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	bg := context.Background()
	proj, err := store.CreateProject(bg, "Test", "test")
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateAPIKey(bg, "k", proj.ID, "hash-k", domain.APIKeyScopeIngest)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(bg)
	var wg sync.WaitGroup
	touch := batchedKeyTouch(ctx, store, &wg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for range 5 {
		if err := touch(ctx, key.KeySHA256); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := store.ListAPIKeys(bg)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.ID == key.ID && !k.LastUsedAt.IsZero() {
			t.Fatalf("last_used_at written before the flush: %v", k.LastUsedAt)
		}
	}

	cancel()
	wg.Wait()
	keys, err = store.ListAPIKeys(bg)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.ID == key.ID && time.Since(k.LastUsedAt) > time.Minute {
			t.Fatalf("last_used_at after shutdown flush = %v", k.LastUsedAt)
		}
	}
}
