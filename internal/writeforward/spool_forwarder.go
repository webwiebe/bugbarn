package writeforward

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/wiebe-xyz/bugbarn/internal/ingest"
	"github.com/wiebe-xyz/bugbarn/internal/ingestresp"
	"github.com/wiebe-xyz/bugbarn/internal/normalize"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// produceCounter counts reader-side Redis write-queue publish attempts, built
// once from the global meter (see tracing.Meter) rather than recreated per
// call. This is the reader-side mirror of ingestproc's writer-side
// bugbarn.consumer.items counter.
var produceCounter metric.Int64Counter

func init() {
	produceCounter, _ = tracing.Meter().Int64Counter(
		"bugbarn.queue.produce",
		metric.WithDescription("Reader-side write-queue publish attempts, by outcome."),
		metric.WithUnit("{call}"),
	)
}

// spooledRequest is a forwardable HTTP write captured by the reader.
type spooledRequest struct {
	ReceivedAt time.Time         `json:"receivedAt"`
	Method     string            `json:"method"`
	Path       string            `json:"path"`
	Headers    map[string]string `json:"headers,omitempty"`
	BodyBase64 string            `json:"bodyBase64"`
}

// Spool buffers fire-and-forget write requests to disk and drains them
// to the upstream writer in the background. Used by reader pods so that ingest
// keeps accepting traffic while the writer is restarting (deploys etc.).
//
// On-disk format is line-delimited JSON; a cursor file tracks the byte offset
// of the last successfully forwarded record. The active segment is rotated
// when it exceeds rotateBytes so we never replay an unbounded log.
type Spool struct {
	dir         string
	writerURL   string
	queue       *queue.RedisQueue // spec 007: when set, drain publishes to Redis instead of HTTP
	maxBodyByte int64
	rotateBytes int64
	logger      *slog.Logger
	client      *http.Client

	mu      sync.Mutex
	file    *os.File
	path    string
	pending atomic.Int64 // records appended but not yet acked

	// resolveSlug maps an ingest API key to the slug of the project it is
	// scoped to, or "" when the key carries no project binding (static
	// env-var keys). An error means the lookup itself failed and the request
	// is retried. Optional; nil disables key-based project resolution.
	resolveSlug func(ctx context.Context, apiKey string) (string, error)

	// resolveEnvironment maps an ingest API key to the environment it is bound
	// to, or "". A queue item carries no key, so what a bound key sent is
	// stamped before it is published. Optional.
	resolveEnvironment func(ctx context.Context, apiKey string) (string, error)
}

// SetProjectResolver wires the API-key → project-slug lookup used to stamp a
// project onto spooled requests that carry no X-BugBarn-Project header.
func (s *Spool) SetProjectResolver(fn func(ctx context.Context, apiKey string) (string, error)) {
	s.resolveSlug = fn
}

const (
	spoolFileName       = "forward.ndjson"
	spoolCursorFileName = "forward-cursor.json"
	defaultRotateBytes  = 64 * 1024 * 1024
)

// Canonical (http.Header.Get) forms of the ingest headers we key the spooled
// record's header map by.
const (
	apiKeyHeader  = "X-Bugbarn-Api-Key"
	projectHeader = "X-Bugbarn-Project"
)

// forwardedHeaders is the allowlist of headers we replay to the writer.
// Restricted to the set the ingest/logs/analytics endpoints actually look at.
var forwardedHeaders = []string{
	"Content-Type",
	apiKeyHeader,
	projectHeader,
	"User-Agent",
}

// openSpool creates the spool directory and opens its append-only file.
func openSpool(dir string) (file *os.File, path string, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", fmt.Errorf("create spool dir: %w", err)
	}
	path = filepath.Join(dir, spoolFileName)
	file, err = openSpoolFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("open spool file: %w", err)
	}
	return file, path, nil
}

// openSpoolFile opens the spool file for appending, creating it when missing.
func openSpoolFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

func NewSpool(dir, writerURL string, maxBodyBytes int64, logger *slog.Logger) (*Spool, error) {
	if dir == "" {
		return nil, errors.New("spool dir is required")
	}
	if writerURL == "" {
		return nil, errors.New("writer url is required")
	}
	file, path, err := openSpool(dir)
	if err != nil {
		return nil, err
	}
	return &Spool{
		dir:         dir,
		writerURL:   writerURL,
		maxBodyByte: maxBodyBytes,
		rotateBytes: defaultRotateBytes,
		logger:      logger,
		client:      &http.Client{Timeout: 5 * time.Second},
		file:        file,
		path:        path,
	}, nil
}

// NewRedisSpool is like NewSpool but drains the spool to a
// Redis write queue instead of forwarding to the writer over HTTP (spec 007).
// The on-disk spool remains the durability anchor: the cursor advances only
// after a successful publish, so a Redis outage backs the spool up without loss.
func NewRedisSpool(dir string, q *queue.RedisQueue, maxBodyBytes int64, logger *slog.Logger) (*Spool, error) {
	if dir == "" {
		return nil, errors.New("spool dir is required")
	}
	if q == nil {
		return nil, errors.New("queue is required")
	}
	file, path, err := openSpool(dir)
	if err != nil {
		return nil, err
	}
	return &Spool{
		dir:         dir,
		queue:       q,
		maxBodyByte: maxBodyBytes,
		rotateBytes: defaultRotateBytes,
		logger:      logger,
		file:        file,
		path:        path,
	}, nil
}

// Forward captures the request body and headers, appends to the spool, and
// responds 202 Accepted. Returns 503 if the spool write fails — the SDK will
// retry, which is the correct behavior for fire-and-forget telemetry.
//
// Event payloads are validated synchronously before spooling so a malformed
// event is dropped here with a 400 rather than queued and silently discarded by
// the writer. This keeps the accepted/dropped distinction honest even on reader
// pods, which return 202 before the writer ever sees the event.
func (s *Spool) Forward(w http.ResponseWriter, r *http.Request) {
	body, drop, ok := s.readBody(r)
	if !ok {
		ingestresp.WriteDropped(w, drop)
		return
	}

	if !bodyHasIngestShape(r.URL.Path, r.Header.Get("Content-Type"), body) {
		drop := ingestresp.DropMalformed
		if kindForPath(r.URL.Path) == queue.KindEvent {
			drop = ingest.EventDrop(normalize.Validate(body))
		}
		ingest.RecordReceived(r.Context(), drop.Reason)
		ingestresp.WriteDropped(w, drop)
		return
	}

	headers := forwardedHeaderValues(r)
	if !s.stampProjectSlug(w, r, headers) {
		return
	}

	// Logs need a project to land in. Reject now rather than accept with a 202
	// and drop the batch in the consumer, which loses the data silently. This
	// mirrors the direct (non-queue) path, which 400s on the same condition.
	//
	// Queue mode only: HTTP mode replays the whole request, API key included, so
	// the writer resolves the project itself and nothing is lost. Only queue.Item
	// narrows the request down to a slug. Events pass either way — they fall back
	// to the Default Project instead of dropping.
	if s.queue != nil && kindForPath(r.URL.Path) == queue.KindLog && headers[projectHeader] == "" {
		http.Error(w, "project required: provide X-BugBarn-Project header or use a project-scoped API key", http.StatusBadRequest)
		return
	}

	rec := spooledRequest{
		ReceivedAt: time.Now().UTC(),
		Method:     r.Method,
		Path:       r.URL.RequestURI(),
		Headers:    headers,
		BodyBase64: base64.StdEncoding.EncodeToString(body),
	}

	if err := s.append(rec); err != nil {
		s.logger.Error("spool forward append failed", "error", err)
		ingestresp.WriteDropped(w, ingestresp.DropUnavailable)
		return
	}

	ingestresp.WriteAccepted(w, "")
}

func (s *Spool) append(rec spooledRequest) error {
	payload, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.file.Write(append(payload, '\n')); err != nil {
		return err
	}
	if err := s.file.Sync(); err != nil {
		return err
	}
	s.pending.Add(1)
	return nil
}

// Pending reports the number of records appended but not yet acked by the
// drain loop. Used by shutdown to decide when it is safe to exit.
func (s *Spool) Pending() int64 {
	return s.pending.Load()
}

// Drain repeatedly reads new records from the spool and forwards them to the
// writer until the context is canceled. Records are acked by advancing a
// persisted cursor so a restart resumes where we left off.
func (s *Spool) Drain(ctx context.Context) {
	for ctx.Err() == nil {
		s.drainStep(ctx)
	}
}

const (
	drainIdleSleep  = 250 * time.Millisecond
	drainErrBackoff = 2 * time.Second
)

// drainStep reads the records after the cursor once and forwards them in order,
// advancing the cursor over the ones the writer took. It sleeps when there is
// nothing to do or something failed, so the caller can loop on it.
func (s *Spool) drainStep(ctx context.Context) {
	offset, err := readCursor(s.dir)
	if err != nil {
		s.logger.Error("spool drain read cursor", "error", err)
		sleepCtx(ctx, drainErrBackoff)
		return
	}

	records, newOffset, err := readRecords(s.path, offset)
	if err != nil {
		s.logger.Error("spool drain read records", "error", err)
		sleepCtx(ctx, drainErrBackoff)
		return
	}

	if len(records) == 0 {
		// Spool is empty up to its current end. Rotate when oversized so we
		// don't keep replaying the same file indefinitely.
		if err := s.maybeRotateLocked(newOffset); err != nil {
			s.logger.Error("spool rotate", "error", err)
		}
		sleepCtx(ctx, drainIdleSleep)
		return
	}

	ackedTo := s.forwardRecords(ctx, records, offset)
	if ackedTo > offset {
		if err := writeCursor(s.dir, ackedTo); err != nil {
			s.logger.Error("spool drain write cursor", "error", err)
		}
	}
}

// drainBatch forwards records in order and stops at the first failure. It
// returns the offset after the last record the writer took and, when one
// failed, that record's index and the error. Each forwarded record leaves the
// pending count.
func (s *Spool) drainBatch(ctx context.Context, records []spooledRequestAt, from int64) (ackedTo int64, failed int, err error) {
	ackedTo = from
	for i, r := range records {
		if err := s.forwardOne(ctx, r.req); err != nil {
			return ackedTo, i, err
		}
		ackedTo = r.endOffset
		s.pending.Add(-1)
	}
	return ackedTo, len(records), nil
}

// forwardRecords forwards a batch for the drain loop and returns the offset
// after the last record the writer took. On a failure it backs off, unless the
// context ended, and the next pass retries from the cursor.
func (s *Spool) forwardRecords(ctx context.Context, records []spooledRequestAt, from int64) int64 {
	ackedTo, failed, err := s.drainBatch(ctx, records, from)
	if err != nil && ctx.Err() == nil {
		s.logger.Warn("spool drain forward failed", "error", err, "path", records[failed].req.Path)
		sleepCtx(ctx, drainErrBackoff)
	}
	return ackedTo
}

// DrainOnce drains everything currently in the spool and returns. Used at
// shutdown so the pod exits with an empty spool. Blocks until the spool is
// empty, the context expires, or a forward fails.
func (s *Spool) DrainOnce(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		offset, err := readCursor(s.dir)
		if err != nil {
			return err
		}
		records, _, err := readRecords(s.path, offset)
		if err != nil {
			return err
		}
		if len(records) == 0 {
			return nil
		}
		ackedTo, _, err := s.drainBatch(ctx, records, offset)
		if err != nil {
			return err
		}
		if err := writeCursor(s.dir, ackedTo); err != nil {
			return err
		}
	}
}

func (s *Spool) forwardOne(ctx context.Context, rec spooledRequest) error {
	if s.queue != nil {
		return s.publishOne(ctx, rec)
	}
	ctx, span := tracing.Tracer().Start(ctx, "forwarder.ForwardOne",
		trace.WithAttributes(
			attribute.String("http.target", s.writerURL+rec.Path),
			attribute.String("http.method", rec.Method),
		),
	)
	defer span.End()

	body, err := base64.StdEncoding.DecodeString(rec.BodyBase64)
	if err != nil {
		// Record is corrupt — drop it so we don't get stuck.
		s.logger.Error("spool record corrupt, dropping", "error", err, "path", rec.Path)
		return nil
	}
	url := s.writerURL + rec.Path
	req, err := http.NewRequestWithContext(ctx, rec.Method, url, bytes.NewReader(body))
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	for k, v := range rec.Headers {
		req.Header.Set(k, v)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	span.SetAttributes(attribute.Int("http.status_code", resp.StatusCode))
	if resp.StatusCode >= 500 {
		err := fmt.Errorf("writer returned %d", resp.StatusCode)
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	// 4xx is a permanent failure for this record — drop and advance.
	if resp.StatusCode >= 400 {
		s.logger.Warn("writer rejected spooled request", "status", resp.StatusCode, "path", rec.Path)
	}
	return nil
}

// publishOne converts a spooled ingest request into a queue.Item and LPUSHes it.
// Returning nil acks the record (cursor advances); returning an error retries.
func (s *Spool) publishOne(ctx context.Context, rec spooledRequest) error {
	if strings.HasPrefix(rec.Path, "/api/v1/alertmanager") {
		return s.publishAlertmanager(ctx, rec)
	}
	kind := kindForPath(rec.Path)
	if kind == "" {
		// Not an ingest path we route through the queue — drop and advance.
		s.logger.Warn("spool record has no queue kind, dropping", "path", rec.Path)
		return nil
	}
	bodyBase64, err := s.stampEnvironment(ctx, rec, kind)
	if err != nil {
		return err
	}
	item := queue.Item{
		Kind:        kind,
		ReceivedAt:  rec.ReceivedAt,
		ContentType: rec.Headers["Content-Type"],
		ProjectSlug: rec.Headers[projectHeader],
		BodyBase64:  bodyBase64,
	}
	err = s.queue.Publish(ctx, []queue.Item{item})
	outcome := "success"
	if err != nil {
		outcome = "error"
	}
	produceCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
	return err
}

func (s *Spool) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil {
		return nil
	}
	err := s.file.Close()
	s.file = nil
	return err
}

func (s *Spool) maybeRotateLocked(currentEnd int64) error {
	if s.rotateBytes <= 0 || currentEnd < s.rotateBytes {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Appends since the read have been answered with 202. Keep the file and
	// rotate on a later pass, once they are forwarded.
	info, err := s.file.Stat()
	if err != nil {
		return err
	}
	if info.Size() > currentEnd {
		return nil
	}
	if err := s.file.Close(); err != nil {
		return err
	}
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := resetCursor(s.dir); err != nil {
		return err
	}
	file, err := openSpoolFile(s.path)
	if err != nil {
		return err
	}
	s.file = file
	return nil
}
