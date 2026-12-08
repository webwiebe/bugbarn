package ingest

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	funnelbarn "github.com/webwiebe/funnelbarn/sdks/go"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/ingestresp"
	"github.com/wiebe-xyz/bugbarn/internal/normalize"
	"github.com/wiebe-xyz/bugbarn/internal/spool"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// ingestReceivedCounter tags every ingest request by its terminal outcome
// (accepted or one of the ingestresp.Drop reasons). Built once from the
// package-global meter; before tracing.Init wires a MeterProvider it is a
// valid no-op instrument, so construction never fails in tests or when
// telemetry is disabled.
var ingestReceivedCounter, _ = tracing.Meter().Int64Counter(
	"bugbarn.ingest.received",
	metric.WithDescription("Ingest requests received, by outcome."),
	metric.WithUnit("{request}"),
)

// recordIngestReceived reports one ingest request's terminal outcome. outcome
// is either "accepted" or an ingestresp.Drop.Reason value.
func recordIngestReceived(ctx context.Context, outcome string) {
	ingestReceivedCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// EventDrop classifies a normalize.Validate error: an empty event gets its own
// reason so a sender that posts one shows up in the drop counts (#289).
func EventDrop(err error) ingestresp.Drop {
	if errors.Is(err, normalize.ErrEmptyEvent) {
		return ingestresp.DropEmptyEvent
	}
	return ingestresp.DropMalformed
}

// RecordReceived counts one ingest request's outcome for callers outside this
// package, such as the reader's forwarder.
func RecordReceived(ctx context.Context, outcome string) { recordIngestReceived(ctx, outcome) }

type Handler struct {
	auth         *auth.Authorizer
	spool        *spool.Spool
	maxBodyBytes int64
	now          func() time.Time
	idFn         func() string
	logger       *slog.Logger

	// deniedAt throttles the denied-key log line: see logDenied.
	deniedMu sync.Mutex
	deniedAt map[string]time.Time

	// keyUseAt throttles the accepted-key log line: see observeKeyUse.
	keyUseMu sync.Mutex
	keyUseAt map[keyUseCaller]time.Time
	// clientIP names a caller's address in that line; nil uses the remote address.
	clientIP func(*http.Request) string

	// funnelbarnLastFired throttles the "event_ingested" product event: see
	// trackEventIngested.
	funnelbarnLastFired sync.Map // map[int64]time.Time, keyed by project ID

	// foreign measures bound keys that name another project (#235); nil disables it.
	foreign *foreignProjectObserver
	// foreignShip also sends the first sighting of each pair to the log store.
	foreignShip func(msg string, attrs map[string]any)
}

// funnelbarnEventThrottle bounds how often the "event_ingested" product event
// fires for a given project. Ingest volume is unbounded (this is the
// error/event intake path, potentially many requests per second per
// project), so tracking every accepted request would flood FunnelBarn with
// noise disproportionate to its value.
//
// There is deliberately no per-event DB lookup here to distinguish a
// project's genuinely *first* event from a routine one: this handler only
// touches the on-disk spool by design (event persistence happens later,
// off the request path, so the single SQLite writer connection is never
// contended by ingest traffic — see cmd/bugbarn/main.go). Adding a query per
// accepted request to check "is this the first event for this project"
// would undo that separation, and a project-level "has received an event"
// flag would need a schema migration. Instead this fires a coarse "project
// is actively sending events" ping at most once per throttle window per
// project — enough for an activation/engagement signal without a migration
// or a hot-path DB read.
const funnelbarnEventThrottle = 5 * time.Minute

// trackEventIngested reports "event_ingested" to FunnelBarn for projectID, at
// most once per funnelbarnEventThrottle window. projectID<=0 means the
// request used the global/static API key rather than a specific project, so
// there is no project to attribute the event to and it is skipped.
func (h *Handler) trackEventIngested(projectID int64, scope, projectSlug string) {
	if projectID <= 0 {
		return
	}
	now := h.now()
	if last, ok := h.funnelbarnLastFired.Load(projectID); ok {
		if now.Sub(last.(time.Time)) < funnelbarnEventThrottle {
			return
		}
	}
	h.funnelbarnLastFired.Store(projectID, now)
	funnelbarn.Track("event_ingested", map[string]any{
		"project_id":   projectID,
		"project_slug": projectSlug,
		"scope":        scope,
	})
}

func NewHandler(authorizer *auth.Authorizer, eventSpool *spool.Spool, maxBodyBytes int64) *Handler {
	if maxBodyBytes <= 0 {
		maxBodyBytes = 1 << 20
	}
	return &Handler{
		auth:         authorizer,
		spool:        eventSpool,
		maxBodyBytes: maxBodyBytes,
		now:          time.Now,
		idFn:         generateIngestID,
		logger:       slog.Default(),
		deniedAt:     map[string]time.Time{},
		keyUseAt:     map[keyUseCaller]time.Time{},
	}
}

// Start blocks until ctx is canceled. It exists for backwards compatibility
// with callers that run it as a goroutine; the actual spool write now happens
// synchronously inside ServeHTTP.
func (h *Handler) Start(ctx context.Context) {
	<-ctx.Done()
}

func (h *Handler) ValidAPIKey(r *http.Request) bool {
	_, ok := h.APIKeyProject(r)
	return ok
}

// RecordKindRelease marks a spool record as a release marker rather than an
// ingest event. The worker dispatches on spool.Record.Kind.
const RecordKindRelease = "release"

// MaxBodyBytes returns the configured maximum request body size.
func (h *Handler) MaxBodyBytes() int64 {
	return h.maxBodyBytes
}

// SpoolRelease enqueues a release-marker payload onto the ingest spool for
// asynchronous creation by the background worker. The raw JSON body is stored
// verbatim and decoded by the worker; projectID is the already-resolved project
// captured at enqueue time. Returns the generated ingest ID.
//
// This keeps release creation off the request path: the worker owns the single
// SQLite writer connection, so a synchronous create contends with event
// persistence and can block for many seconds under load.
func (h *Handler) SpoolRelease(projectID int64, contentType, remoteAddr string, body []byte) (string, error) {
	if h == nil || h.spool == nil {
		return "", errors.New("ingest spool unavailable")
	}
	record := spool.Record{
		IngestID:      h.idFn(),
		ReceivedAt:    h.now().UTC(),
		Kind:          RecordKindRelease,
		ContentType:   contentType,
		RemoteAddr:    remoteAddr,
		ContentLength: int64(len(body)),
		BodyBase64:    base64.StdEncoding.EncodeToString(body),
		ProjectID:     projectID,
	}
	if err := h.spool.Append(record); err != nil {
		return "", err
	}
	return record.IngestID, nil
}

// APIKeyProject validates the API key from the request and returns the
// associated project ID. For env-var static keys, projectID=0 is returned.
// Both full-scope and ingest-scope keys are accepted here.
func (h *Handler) APIKeyProject(r *http.Request) (projectID int64, ok bool) {
	pid, _, valid := h.APIKeyProjectScope(r)
	return pid, valid
}

// APIKeyProjectScope validates the API key and returns project ID, scope, and ok.
func (h *Handler) APIKeyProjectScope(r *http.Request) (projectID int64, scope string, ok bool) {
	projectID, scope, ok, _ = h.CheckAPIKey(r)
	return projectID, scope, ok
}

// CheckAPIKey is APIKeyProjectScope that tells a rejected key from a key check
// that failed: when the key store errors, ok is false and err wraps
// auth.ErrKeyLookup. Callers answer that with a retryable status (503), because
// a 401 makes an SDK drop the event or check-in for good.
func (h *Handler) CheckAPIKey(r *http.Request) (projectID int64, scope string, ok bool, err error) {
	id, ok, err := h.CheckKey(r)
	return id.ProjectID, id.Scope, ok, err
}

// CheckKey is CheckAPIKey that returns everything known about the key, the
// environment it is bound to included.
func (h *Handler) CheckKey(r *http.Request) (id auth.KeyIdentity, ok bool, err error) {
	if h == nil || h.auth == nil {
		return auth.KeyIdentity{Scope: "full"}, true, nil
	}
	slug := r.Header.Get("x-bugbarn-project")
	id, ok, err = h.auth.CheckIdentity(r.Context(), r.Header.Get(auth.HeaderAPIKey), slug)
	switch {
	case err != nil:
		h.logger.WarnContext(r.Context(), "ingest api key lookup failed; answering retryable", "path", r.URL.Path, "error", err)
	case !ok:
		h.logDenied(r)
	default:
		h.observeProjectHeader(r.Context(), id.ProjectID, id.Scope, slug)
		h.observeKeyUse(r, id)
	}
	return id, ok, err
}

// authorize checks the request's API key. A nil deny means the key is good; a
// key that is rejected denies with DropUnauthorized, and a key check that failed
// in the store with the retryable DropUnavailable.
func (h *Handler) authorize(r *http.Request) (id auth.KeyIdentity, deny *ingestresp.Drop) {
	id, ok, err := h.CheckKey(r)
	switch {
	case err != nil:
		return auth.KeyIdentity{}, &ingestresp.DropUnavailable
	case !ok:
		return auth.KeyIdentity{}, &ingestresp.DropUnauthorized
	}
	return id, nil
}

// authorizedBody is a request body that passed the checks both ingest entry
// points share, with the identity of its API key.
type authorizedBody struct {
	body []byte
	key  auth.KeyIdentity
}

// readAuthorizedBody runs the protocol ServeHTTP and ServeAlertmanagerHTTP
// share: the handler is wired, the method is POST, the API key is good and the
// body fits the size limit. Each refusal records its outcome on the received
// counter and the span and writes the response, and ok is false. The caller
// records the outcome of everything after the read.
func (h *Handler) readAuthorizedBody(w http.ResponseWriter, r *http.Request, span trace.Span) (req authorizedBody, ok bool) {
	ctx := r.Context()
	if h == nil || h.auth == nil || h.spool == nil {
		recordIngestReceived(ctx, ingestresp.DropUnavailable.Reason)
		ingestresp.WriteDropped(w, ingestresp.DropUnavailable)
		return authorizedBody{}, false
	}

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return authorizedBody{}, false
	}

	key, deny := h.authorize(r)
	if deny != nil {
		span.SetStatus(codes.Error, deny.Reason)
		recordIngestReceived(ctx, deny.Reason)
		ingestresp.WriteDropped(w, *deny)
		return authorizedBody{}, false
	}

	defer func() { _ = r.Body.Close() }()

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.maxBodyBytes))
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			recordIngestReceived(ctx, ingestresp.DropTooLarge.Reason)
			ingestresp.WriteDropped(w, ingestresp.DropTooLarge)
			return authorizedBody{}, false
		}

		recordIngestReceived(ctx, ingestresp.DropMalformed.Reason)
		ingestresp.WriteDropped(w, ingestresp.DropMalformed)
		return authorizedBody{}, false
	}
	return authorizedBody{body: body, key: key}, true
}

// spoolDrop maps a failed spool append to its response: a full spool is
// retryable backpressure, anything else is the ingest being unavailable.
func spoolDrop(err error) ingestresp.Drop {
	if errors.Is(err, spool.ErrFull) {
		return ingestresp.DropSpoolFull
	}
	return ingestresp.DropUnavailable
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, span := tracing.Tracer().Start(r.Context(), "ingest.Receive")
	defer span.End()
	r = r.WithContext(ctx)

	req, ok := h.readAuthorizedBody(w, r, span)
	if !ok {
		return
	}
	body := req.body

	// Validate synchronously so a malformed event is dropped here with a clear
	// 400 instead of being durably queued and then silently discarded by the
	// worker. A body that passes this check will not fail to parse downstream,
	// so the 202 below honestly means "accepted".
	if err := normalize.Validate(body); err != nil {
		drop := EventDrop(err)
		span.SetStatus(codes.Error, drop.Reason)
		recordIngestReceived(ctx, drop.Reason)
		ingestresp.WriteDropped(w, drop)
		return
	}
	body = normalize.StampEnvironment(body, req.key.Environment)

	record := spool.Record{
		IngestID:      h.idFn(),
		ReceivedAt:    h.now().UTC(),
		ContentType:   r.Header.Get("Content-Type"),
		RemoteAddr:    r.RemoteAddr,
		ContentLength: int64(len(body)),
		BodyBase64:    base64.StdEncoding.EncodeToString(body),
		ProjectSlug:   r.Header.Get("x-bugbarn-project"),
	}

	span.SetAttributes(
		attribute.String("ingest_id", record.IngestID),
		attribute.String("project_slug", record.ProjectSlug),
		attribute.Int64("content_length", record.ContentLength),
	)

	_, spoolSpan := tracing.Tracer().Start(ctx, "ingest.SpoolAppend")
	if err := h.spool.Append(record); err != nil {
		spoolSpan.SetStatus(codes.Error, err.Error())
		spoolSpan.End()
		drop := spoolDrop(err)
		recordIngestReceived(ctx, drop.Reason)
		ingestresp.WriteDropped(w, drop)
		return
	}
	spoolSpan.End()

	recordIngestReceived(ctx, "accepted")
	h.trackEventIngested(req.key.ProjectID, req.key.Scope, record.ProjectSlug)
	ingestresp.WriteAccepted(w, record.IngestID)
}

// ServeAlertmanagerHTTP accepts an Alertmanager webhook envelope and appends
// one native event record per alert in a single durable spool write.
func (h *Handler) ServeAlertmanagerHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, span := tracing.Tracer().Start(r.Context(), "ingest.ReceiveAlertmanager")
	defer span.End()
	r = r.WithContext(ctx)

	req, ok := h.readAuthorizedBody(w, r, span)
	if !ok {
		return
	}

	payloads, err := AlertmanagerEvents(req.body)
	if err != nil {
		span.SetStatus(codes.Error, "malformed payload")
		recordIngestReceived(ctx, ingestresp.DropMalformed.Reason)
		ingestresp.WriteDropped(w, ingestresp.DropMalformed)
		return
	}
	now := h.now().UTC()
	slug := r.Header.Get("x-bugbarn-project")
	records := make([]spool.Record, 0, len(payloads))
	for _, payload := range payloads {
		payload = normalize.StampEnvironment(payload, req.key.Environment)
		records = append(records, spool.Record{
			IngestID: h.idFn(), ReceivedAt: now, ContentType: "application/json",
			RemoteAddr: r.RemoteAddr, ContentLength: int64(len(payload)),
			BodyBase64:  base64.StdEncoding.EncodeToString(payload),
			ProjectSlug: slug,
		})
	}
	if err := h.spool.AppendBatch(records); err != nil {
		span.SetStatus(codes.Error, err.Error())
		drop := spoolDrop(err)
		recordIngestReceived(ctx, drop.Reason)
		ingestresp.WriteDropped(w, drop)
		return
	}
	recordIngestReceived(ctx, "accepted")
	h.trackEventIngested(req.key.ProjectID, req.key.Scope, slug)
	ingestresp.WriteAccepted(w, "")
}

func generateIngestID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return time.Now().UTC().Format("20060102T150405.000000000Z") + "-fallback"
	}

	return hex.EncodeToString(raw[:])
}
