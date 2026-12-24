package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"syscall"

	"github.com/wiebe-xyz/bugbarn/internal/api"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/ingestproc"
	keyrequestsvc "github.com/wiebe-xyz/bugbarn/internal/service/keyrequests"
	logsvc "github.com/wiebe-xyz/bugbarn/internal/service/logs"
	projectsvc "github.com/wiebe-xyz/bugbarn/internal/service/projects"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// cliActor is the name the audit lines carry for decisions taken here.
const cliActor = "admin-cli"

const usageText = `usage: bugbarn [command]

  (no command) or serve             start the server
  version                           print the version
  user create --username --password
  project create --name [--slug]
  project approve --slug
  project renumber
  key-request approve <id>
  apikey create|find|revoke
  db snapshot-settings --out
  worker-once
`

// runProjectApprove handles: bugbarn project approve --slug <slug>
//
// It does what the dashboard's approve button does: activates the project and
// replays the events held while it was pending.
func runProjectApprove(cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("project approve", flag.ContinueOnError)
	slug := fs.String("slug", "", "slug of the project to approve")
	if err := fs.Parse(args); err != nil {
		return err
	}
	*slug = strings.TrimSpace(*slug)
	if *slug == "" {
		return fmt.Errorf("--slug is required")
	}
	store, err := storage.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	logger := slog.Default()
	publisher, _ := wireAlerting(cfg, store, logger)
	processor := ingestproc.NewProcessor(store, publisher, logger, cfg.AutoApproveProjects)
	logs := logsvc.New(store.LogStore, logger, logsvc.WithTransient(storage.IsTransient))
	projects := projectsvc.New(api.NewProjectRepo(store.Domains()), logger)
	projects.SetHeldReplayer(ingestproc.NewReplayer(store, processor, logs, logger))
	if err := projects.Approve(context.Background(), *slug); err != nil {
		return fmt.Errorf("approve project %q: %w", *slug, err)
	}
	logger.Info("audit: project approved", "slug", *slug, "actor", cliActor)
	return nil
}

// runKeyRequest handles: bugbarn key-request approve <id>
//
// Approving only marks the request. The requester claims the key by polling, so
// no key value exists here to print.
func runKeyRequest(cfg config.Config, args []string) error {
	if len(args) != 2 || args[0] != "approve" || strings.TrimSpace(args[1]) == "" {
		return fmt.Errorf("usage: bugbarn key-request approve <id>")
	}
	id := strings.TrimSpace(args[1])
	store, err := storage.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	logger := slog.Default()
	requests := keyrequestsvc.New(store.Domains().KeyRequests, logger)
	if err := requests.Approve(context.Background(), id, cliActor); err != nil {
		return fmt.Errorf("approve key request %q: %w", id, err)
	}
	logger.Info("audit: key request approved", "request_id", id, "actor", cliActor)
	return nil
}

// refuseSecondServer stops a bare `bugbarn` typed next to a running server
// before it opens the database or starts any job, and shows the commands.
func refuseSecondServer(addr string, w io.Writer) error {
	l, err := net.Listen("tcp", addr)
	if err == nil {
		return l.Close()
	}
	if !errors.Is(err, syscall.EADDRINUSE) {
		return nil // serving reports any other listen error itself
	}
	_, _ = fmt.Fprint(w, usageText)
	return fmt.Errorf("not starting a server: %s is already in use", addr)
}
