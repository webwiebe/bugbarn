package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/config"
)

func TestRunSubcommandLeavesUnknownArgumentsToTheServer(t *testing.T) {
	for _, args := range [][]string{nil, {}, {"serve"}, {"--addr=:8080"}} {
		if handled, err := runSubcommand(config.Config{}, args); handled || err != nil {
			t.Errorf("args %v: handled=%v err=%v, want unhandled", args, handled, err)
		}
	}
}

func TestRunSubcommandHandlesVersion(t *testing.T) {
	for _, arg := range []string{"version", "--version", "-v"} {
		if handled, err := runSubcommand(config.Config{}, []string{arg}); !handled || err != nil {
			t.Errorf("%s: handled=%v err=%v, want handled", arg, handled, err)
		}
	}
}

// A spool directory that cannot be created fails the open after the database is
// already open; the writer must release it instead of leaving it to the process.
func TestOpenWriterStorageFailsWhenTheSpoolCannotBeCreated(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		DBPath:   filepath.Join(dir, "bugbarn.db"),
		SpoolDir: filepath.Join(blocker, "spool"),
	}
	ws, err := openWriterStorage(cfg, slog.Default())
	if err == nil {
		ws.Close()
		t.Fatal("openWriterStorage succeeded with an uncreatable spool directory")
	}
	if ws != nil {
		t.Errorf("writerStorage = %v, want nil on error", ws)
	}
}
