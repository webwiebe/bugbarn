package writeforward

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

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
	sink        sink // where drain takes the records: the writer over HTTP or the Redis write queue (spec 007)
	maxBodyByte int64
	rotateBytes int64
	logger      *slog.Logger

	mu      sync.Mutex
	file    *os.File
	path    string
	pending atomic.Int64 // records appended but not yet acked
	acked   atomic.Int64 // byte offset the cursor has reached
	// maxBacklog caps the bytes appended but not yet acked. Past it Forward
	// answers 429 spool_full, so a writer that stays down cannot fill the disk.
	maxBacklog int64

	// resolveSlug maps an ingest API key to the slug of the project it is
	// scoped to, or "" when the key carries no project binding (static
	// env-var keys). An error means the lookup itself failed and the request
	// is retried. Optional; nil disables key-based project resolution.
	resolveSlug func(ctx context.Context, apiKey string) (string, error)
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
	defaultMaxBacklog   = 1024 * 1024 * 1024
)

var errSpoolFull = errors.New("spool backlog is full")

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
	return (&Spool{
		dir:         dir,
		sink:        &httpSink{writerURL: writerURL, client: &http.Client{Timeout: 5 * time.Second}, logger: logger},
		maxBodyByte: maxBodyBytes,
		rotateBytes: defaultRotateBytes,
		logger:      logger,
		file:        file,
		path:        path,
		maxBacklog:  defaultMaxBacklog,
	}).restore()
}

// restore reads what a previous process left on disk: the cursor, and the
// records still behind it, so Pending starts at the backlog instead of at zero
// and the drain does not take it negative.
func (s *Spool) restore() (*Spool, error) {
	offset, err := readCursor(s.dir)
	if err != nil {
		return nil, err
	}
	n, err := countRecords(s.path, offset)
	if err != nil {
		return nil, err
	}
	s.acked.Store(offset)
	s.pending.Store(n)
	return s, nil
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
	return (&Spool{
		dir:         dir,
		sink:        &queueSink{queue: q, logger: logger},
		maxBodyByte: maxBodyBytes,
		rotateBytes: defaultRotateBytes,
		logger:      logger,
		file:        file,
		path:        path,
		maxBacklog:  defaultMaxBacklog,
	}).restore()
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

	// A sink may turn a request away now rather than accept it with a 202 and
	// lose it later (the queue sink refuses logs with no project).
	if reason := s.sink.refuse(r.URL.Path, headers); reason != "" {
		http.Error(w, reason, http.StatusBadRequest)
		return
	}

	rec := spooledRequest{
		ReceivedAt: time.Now().UTC(),
		Method:     r.Method,
		Path:       r.URL.RequestURI(),
		Headers:    headers,
		BodyBase64: base64.StdEncoding.EncodeToString(body),
	}

	if err := s.append(r.Context(), rec); err != nil {
		if errors.Is(err, errSpoolFull) {
			s.logger.Warn("spool forward refused: backlog is full", "max_backlog_bytes", s.maxBacklog)
			ingestresp.WriteDropped(w, ingestresp.DropSpoolFull)
			return
		}
		s.logger.Error("spool forward append failed", "error", err)
		ingestresp.WriteDropped(w, ingestresp.DropUnavailable)
		return
	}

	ingestresp.WriteAccepted(w, "")
}

// append writes rec to the spool and syncs it before it returns. The
// spool.Append span splits the time into the wait for the other requests of
// this process and the fsync.
func (s *Spool) append(ctx context.Context, rec spooledRequest) error {
	_, span := tracing.Tracer().Start(ctx, "spool.Append")
	defer span.End()

	payload, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	waitFrom := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	span.SetAttributes(attribute.Int64("spool.lock_wait_ms", time.Since(waitFrom).Milliseconds()))
	if s.maxBacklog > 0 {
		info, err := s.file.Stat()
		if err != nil {
			return err
		}
		if info.Size()-s.acked.Load() >= s.maxBacklog {
			return errSpoolFull
		}
	}
	if _, err := s.file.Write(append(payload, '\n')); err != nil {
		return err
	}
	syncFrom := time.Now()
	if err := s.file.Sync(); err != nil {
		return err
	}
	span.SetAttributes(attribute.Int64("spool.fsync_ms", time.Since(syncFrom).Milliseconds()))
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

	records, newOffset, err := readRecordsLimit(s.path, offset, drainBatchRecords)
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

	failed, fwdErr, curErr := s.advance(ctx, records, offset)
	if curErr != nil {
		s.logger.Error("spool drain write cursor", "error", curErr)
	}
	if fwdErr != nil && ctx.Err() == nil {
		s.logger.Warn("spool drain forward failed", "error", fwdErr, "path", records[failed].req.Path)
		sleepCtx(ctx, drainErrBackoff)
	}
}

// drainBatch forwards records in order and stops at the first failure. It
// returns the offset after the last record the writer took and, when one
// failed, that record's index and the error. Each forwarded record leaves the
// pending count.
func (s *Spool) drainBatch(ctx context.Context, records []spooledRequestAt, from int64) (ackedTo int64, failed int, err error) {
	ackedTo = from
	for i, r := range records {
		if err := s.sink.send(ctx, r.req); err != nil {
			return ackedTo, i, err
		}
		ackedTo = r.endOffset
		s.pending.Add(-1)
	}
	return ackedTo, len(records), nil
}

// advance forwards a batch in order and saves the cursor over the records the
// writer took, also when a later record failed: a record sent twice is a
// duplicate write. It is the one path the drain loop and the shutdown flush share.
// failed is the index of the record that failed, fwdErr its error and curErr the
// error of saving the cursor.
func (s *Spool) advance(ctx context.Context, records []spooledRequestAt, from int64) (failed int, fwdErr, curErr error) {
	ackedTo, failed, fwdErr := s.drainBatch(ctx, records, from)
	if ackedTo > from {
		if curErr = writeCursor(s.dir, ackedTo); curErr == nil {
			s.acked.Store(ackedTo)
		}
	}
	return failed, fwdErr, curErr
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
		records, _, err := readRecordsLimit(s.path, offset, drainBatchRecords)
		if err != nil {
			return err
		}
		if len(records) == 0 {
			return nil
		}
		_, fwdErr, curErr := s.advance(ctx, records, offset)
		if curErr != nil {
			return curErr
		}
		if fwdErr != nil {
			return fwdErr
		}
	}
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
	s.acked.Store(0)
	file, err := openSpoolFile(s.path)
	if err != nil {
		return err
	}
	s.file = file
	return nil
}
