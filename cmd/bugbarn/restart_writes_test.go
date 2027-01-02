package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/wiebe-xyz/bugbarn/internal/analytics"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/domainevents"
	"github.com/wiebe-xyz/bugbarn/internal/ingestproc"
	logsvc "github.com/wiebe-xyz/bugbarn/internal/service/logs"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
	"github.com/wiebe-xyz/bugbarn/internal/writeforward"
)

// An event, a check-in and a page view sent while the writer is down, as it is for the
// length of a migration, all arrive (#319).
func TestEventAndCheckInSentDuringAWriterRestartArrive(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var jobs *backgroundJobs
	t.Cleanup(func() {
		cancel()
		if jobs != nil {
			jobs.wg.Wait()
		}
	})
	dir := t.TempDir()
	store, err := storage.Open(filepath.Join(dir, "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	project, err := store.CreateProject(ctx, "geo", "geo")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("geo-key"))
	if _, err := store.CreateAPIKey(ctx, "geo", project.ID, hex.EncodeToString(sum[:]), domain.APIKeyScopeIngest); err != nil {
		t.Fatal(err)
	}

	redis := miniredis.RunT(t)
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close() // nothing listens: the writer is migrating
	cfg := config.Config{
		RedisQueueURL: "redis://" + redis.Addr(), WriterURL: down.URL,
		SpoolDir: filepath.Join(dir, "spool"), MaxBodyBytes: 1 << 20,
	}
	t.Setenv("BUGBARN_SPOOL_DIR", cfg.SpoolDir)
	logger := slog.New(slog.DiscardHandler)
	spool, closeSpool, err := openReaderSpool(cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	drained := make(chan struct{})
	t.Cleanup(func() { cancel(); <-drained; closeSpool() })
	go func() { defer close(drained); spool.Drain(ctx) }()

	authorizer, err := newAPIAuthorizer(cfg, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	spool.SetProjectResolver(resolveProjectFn(authorizer, store, logger))
	reader, closeViews := newReaderServer(cfg, readerParts{
		store: store, authorizer: authorizer, logins: readerLogins{},
		forwarder: writeforward.NewProxy(cfg.WriterURL), spool: spool, logger: logger,
	})
	t.Cleanup(closeViews)
	closeQueue, err := wireCheckInQueue(cfg, reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeQueue)

	send := func(path, body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-BugBarn-API-Key", "geo-key")
		rr := httptest.NewRecorder()
		reader.ServeHTTP(rr, req)
		if rr.Code != http.StatusAccepted {
			t.Fatalf("POST %s = %d, want 202: %s", path, rr.Code, rr.Body)
		}
	}
	event, err := os.ReadFile("../../specs/001-personal-error-tracker/fixtures/example-event.json")
	if err != nil {
		t.Fatal(err)
	}
	before := time.Now().UTC()
	send("/api/v1/events", string(event))
	send("/api/v1/monitors/nightly/check-ins", `{"status":"ok","interval":"1h"}`)
	send("/api/v1/analytics/collect?project=geo", `{"pathname":"/pricing","hostname":"geo.test"}`)
	after := time.Now().UTC()

	// The writer is ready.
	jobs = &backgroundJobs{logger: logger}
	processor := ingestproc.NewProcessor(store, &domainevents.IssuePublisher{}, logger, true)
	startWriteQueueConsumer(ctx, cfg, store, processor, logsvc.New(store.LogStore, logger), jobs, logger)

	scoped := domain.WithProjectID(ctx, project.ID)
	within := func(at time.Time) bool { return !at.Before(before) && !at.After(after) }
	deadline := time.Now().Add(30 * time.Second)
	for {
		monitors, err := store.ListMonitors(ctx, project.ID)
		if err != nil {
			t.Fatal(err)
		}
		issues, err := store.ListIssues(scoped)
		if err != nil {
			t.Fatal(err)
		}
		views, err := store.QueryOverview(ctx, analytics.Query{ProjectID: project.ID, Start: before.Add(-time.Hour), End: before.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		if len(monitors) == 1 && len(issues) == 1 && views.Pageviews == 1 {
			events, _, err := store.ListIssueEvents(scoped, issues[0].ID, 10, 0)
			if err != nil {
				t.Fatal(err)
			}
			if !within(monitors[0].LastCheckInAt) {
				t.Fatalf("check-in stored at %v, sent between %v and %v", monitors[0].LastCheckInAt, before, after)
			}
			if len(events) != 1 || !within(events[0].ReceivedAt) {
				t.Fatalf("events %+v, want one received between %v and %v", events, before, after)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("stored %d monitors, %d issues and %d page views, want 1 each", len(monitors), len(issues), views.Pageviews)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
