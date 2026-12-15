package main

import (
	"context"
	"log/slog"
	"sync"

	"github.com/wiebe-xyz/bugbarn/internal/api"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/ingesthealth"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
	"github.com/wiebe-xyz/bugbarn/internal/spool"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// startIngestHealthMonitor wires the ingest-liveness monitor and publishes its
// snapshot into the health endpoint. It runs in both reader and writer pods: the
// writer additionally sees the WAL, but the reader is what the external health
// probe hits, so it must independently detect a stall (no event persisted for
// too long, or a growing write-queue backlog) even when the writer is wedged,
// the gap that hid the 2026-06-21 outage for five days.
func startIngestHealthMonitor(ctx context.Context, cfg config.Config, store *storage.Store, apiServer *api.Server, budget ingesthealth.MailBudget, logger *slog.Logger, wg *sync.WaitGroup) {
	deps := ingesthealth.Deps{
		LastEventAt: store.LastEventReceivedAt,
		DBPath:      cfg.DBPath,
	}
	if cfg.RedisQueueURL != "" {
		if q, err := queue.NewRedisQueueLazy(cfg.RedisQueueURL); err == nil {
			deps.QueueDepth = q.Len
			deps.QueueHead = queueHeadSource(q)
		} else {
			logger.Warn("ingest-health: write-queue depth unavailable", "error", err)
		}
	}
	deps.SpoolBacklog = spoolBacklogSource(cfg, logger)
	monitor := ingesthealth.New(ingesthealth.Config{
		Environment: cfg.Environment,
		StaleAfter:  cfg.IngestHealth.StaleAfter,
	}, deps, logger)
	// Out-of-band channels: an alert about ingest being broken cannot be
	// delivered through ingest (see the ingesthealth package doc). Unconfigured
	// channels construct to nil and are skipped.
	monitor.AddNotifier(
		ingesthealth.NewWebhookNotifier(cfg.IngestHealth.AlertWebhookURL),
		ingesthealth.NewEmailNotifier(cfg.Digest.Mail, cfg.IngestHealth.AlertEmail).WithBudget(budget),
	)
	apiServer.SetIngestHealth(monitor.Snapshot)
	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		monitor.Start(ctx)
	}()
}

// queueHeadSource reads the oldest write-queue entry for the ingest-health
// monitor, which uses it to tell a stuck queue from a busy one.
func queueHeadSource(q *queue.RedisQueue) func(context.Context) (ingesthealth.QueueHead, error) {
	return func(ctx context.Context) (ingesthealth.QueueHead, error) {
		id, received, err := q.Oldest(ctx)
		return ingesthealth.QueueHead{ID: id, ReceivedAt: received}, err
	}
}

// spoolBacklogSource returns the reader of the writer spool's backlog for the
// ingest-health monitor, or nil when this process cannot see that spool. The
// writer and the monolith read their own spool; a reader reads the writer's
// through BUGBARN_WRITER_SPOOL_DIR on the shared volume, the same way it asks
// Redis for the queue depth. A path that cannot be read at startup is skipped
// with a warning, so a wrong path does not log an error every sample.
func spoolBacklogSource(cfg config.Config, logger *slog.Logger) func(context.Context) (ingesthealth.SpoolBacklog, error) {
	dir := cfg.SpoolDir
	if cfg.Mode == "reader" {
		dir = cfg.IngestHealth.WriterSpoolDir
	}
	if dir == "" {
		return nil
	}
	if _, err := spool.ReadBacklog(dir); err != nil {
		logger.Warn("ingest-health: spool backlog unavailable", "dir", dir, "error", err)
		return nil
	}
	return func(context.Context) (ingesthealth.SpoolBacklog, error) {
		b, err := spool.ReadBacklog(dir)
		if err != nil {
			return ingesthealth.SpoolBacklog{}, err
		}
		return ingesthealth.SpoolBacklog{Bytes: b.Bytes, LastAdvanceAt: b.LastAdvanceAt}, nil
	}
}
