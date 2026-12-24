package main

import (
	"bytes"
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

func adminCLIStore(t *testing.T) (config.Config, *storage.Store) {
	t.Helper()
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "bugbarn.db")}
	store, err := storage.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return cfg, store
}

func TestProjectApproveActivatesThePendingProject(t *testing.T) {
	cfg, store := adminCLIStore(t)
	ctx := context.Background()
	if _, err := store.EnsureProjectPending(ctx, "worktodo"); err != nil {
		t.Fatal(err)
	}

	handled, err := runSubcommand(cfg, []string{"project", "approve", "--slug", "worktodo"})
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	project, err := store.ProjectBySlug(ctx, "worktodo")
	if err != nil {
		t.Fatal(err)
	}
	if project.Status != "active" {
		t.Fatalf("status = %q, want active", project.Status)
	}
}

func TestProjectApproveRefusesUnknownOrMissingSlug(t *testing.T) {
	cfg, _ := adminCLIStore(t)
	for _, args := range [][]string{
		{"project", "approve"},
		{"project", "approve", "--slug", "nope"},
		{"project", "approve", "--bogus"},
	} {
		if handled, err := runSubcommand(cfg, args); !handled || err == nil {
			t.Errorf("args %v: handled=%v err=%v, want an error", args, handled, err)
		}
	}
}

func TestKeyRequestApprove(t *testing.T) {
	cfg, store := adminCLIStore(t)
	ctx := context.Background()
	project, err := store.EnsureProjectPending(ctx, "worktodo")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	err = store.Domains().KeyRequests.CreateKeyRequest(ctx, domain.KeyRequest{
		ID:        "req-1",
		ProjectID: project.ID,
		Label:     "ci",
		Status:    "pending",
		CreatedAt: now,
		ExpiresAt: now.Add(time.Hour),
	}, "0000")
	if err != nil {
		t.Fatal(err)
	}

	approve := []string{"key-request", "approve", "req-1"}
	if handled, err := runSubcommand(cfg, approve); !handled || err != nil {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	for _, args := range [][]string{
		approve, // already decided
		{"key-request", "approve", "unknown"},
		{"key-request", "approve"},
		{"key-request"},
	} {
		if handled, err := runSubcommand(cfg, args); !handled || err == nil {
			t.Errorf("args %v: handled=%v err=%v, want an error", args, handled, err)
		}
	}
}

func TestUnknownCommandDoesNotStartAServer(t *testing.T) {
	if handled, err := runSubcommand(config.Config{}, []string{"porject"}); !handled || err == nil {
		t.Errorf("handled=%v err=%v, want an error", handled, err)
	}
	if handled, err := runSubcommand(config.Config{}, []string{"help"}); !handled || err != nil {
		t.Errorf("help: handled=%v err=%v", handled, err)
	}
}

func TestRefuseSecondServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()

	var usage bytes.Buffer
	if err := refuseSecondServer(addr, &usage); err == nil {
		t.Fatal("want an error while the address is in use")
	}
	if !strings.Contains(usage.String(), "project approve --slug") {
		t.Errorf("usage = %q", usage.String())
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := refuseSecondServer(addr, &usage); err != nil {
		t.Errorf("free address: %v", err)
	}
}
