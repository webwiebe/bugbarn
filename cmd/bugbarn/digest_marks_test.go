package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

func TestDigestMarksKeepTheLastRunInTheDatabase(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	marks := digestMarks{settings: store.Domains().Settings}
	ctx := context.Background()

	if at, err := marks.LastRun(ctx); err != nil || !at.IsZero() {
		t.Fatalf("first LastRun = %v, %v; want the zero time", at, err)
	}
	ran := time.Date(2026, 12, 13, 8, 24, 0, 0, time.UTC)
	if err := marks.RecordRun(ctx, ran); err != nil {
		t.Fatal(err)
	}
	if at, err := marks.LastRun(ctx); err != nil || !at.Equal(ran) {
		t.Fatalf("LastRun = %v, %v; want %v", at, err, ran)
	}
}
